package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyDoesNotDelegateDestinationChecksToEnvironmentProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:12345")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:12345")
	for _, allowLAN := range []bool{false, true} {
		cfg := defaultBrowserSettings()
		cfg.AllowLocalNetwork = allowLAN
		if browserProxyTransport(cfg).Proxy != nil {
			t.Fatal("environment proxy can bypass destination checks")
		}
	}
}

func TestProxyLogoutCancelsInflightRequest(t *testing.T) {
	started := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer up.Close()
	h, prefix, sess := proxyTestHandler(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, prefix+"?u="+url.QueryEscape(up.URL), nil))
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream never started")
	}
	destroySession(sess.Token)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("logout left proxy request running")
	}
}

func proxyTestHandler(t *testing.T) (http.Handler, string, *AuthSession) {
	t.Helper()
	oldRoot := projectRoot
	projectRoot = t.TempDir()
	t.Cleanup(func() { projectRoot = oldRoot })
	cfg := defaultBrowserSettings()
	cfg.AllowLocalNetwork = true
	saveBrowserSettings(projectRoot, cfg)
	sess, err := createAuthSession(mustTestOwnerUser(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { destroySession(sess.Token) })
	mux := http.NewServeMux()
	mountBrowserEndpoints(mux)
	return mux, "/api/proxy/" + getOrCreateProxyToken(sess), sess
}

func TestProxyIsolationAndConnectionReuse(t *testing.T) {
	var connections atomic.Int32
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Set-Cookie", "upstream=secret; Path=/")
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/next", http.StatusFound)
			return
		}
		io.WriteString(w, "<html><body>upstream</body></html>")
	}))
	up.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			connections.Add(1)
		}
	}
	up.Start()
	defer up.Close()
	h, prefix, _ := proxyTestHandler(t)
	for _, target := range []string{up.URL, up.URL, up.URL + "/redirect"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, prefix+"?u="+url.QueryEscape(target), nil))
		if w.Code != 200 && w.Code != 302 {
			t.Fatalf("proxy failed: %d %s", w.Code, w.Body.String())
		}
		policy := w.Header().Get("Content-Security-Policy")
		if !strings.Contains(policy, "sandbox allow-forms") || strings.Contains(policy, "allow-same-origin") {
			t.Errorf("missing opaque server-enforced sandbox: %q", policy)
		}
		if w.Header().Get("Set-Cookie") != "" {
			t.Error("upstream cookie leaked to browser")
		}
	}
	if connections.Load() != 1 {
		t.Errorf("three requests opened %d connections, want one pooled connection", connections.Load())
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, prefix+"?u=file:///etc/hosts", nil))
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Error("error response missing sandbox")
	}
}

func TestProxyRejectsPartialBodies(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method == http.MethodPost {
			io.Copy(io.Discard, r.Body)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, strings.Repeat("x", 8*1024*1024+1))
	}))
	defer up.Close()
	h, prefix, _ := proxyTestHandler(t)
	target := prefix + "?u=" + url.QueryEscape(up.URL)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, target, strings.NewReader(strings.Repeat("x", 8*1024*1024+1))))
	if w.Code != http.StatusRequestEntityTooLarge || hits.Load() != 0 {
		t.Errorf("oversized POST forwarded: status=%d upstream hits=%d", w.Code, hits.Load())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	if w.Code != http.StatusBadGateway {
		t.Errorf("oversized upstream document served: status=%d", w.Code)
	}
}

func TestProxyCookieScope(t *testing.T) {
	root := t.TempDir()
	u, _ := url.Parse("https://attacker.example.com/account")
	storeUpstreamCookies(root, u, []*http.Cookie{{Name: "super", Value: "x", Domain: "com"}, {Name: "path", Value: "x", Path: "/account"}})
	victim, _ := url.Parse("https://victim.com/")
	if len(cookiesForUpstreamURL(root, victim)) != 0 {
		t.Error("public suffix cookie crossed site boundary")
	}
	otherPath, _ := url.Parse("https://attacker.example.com/accounting")
	if len(cookiesForUpstreamURL(root, otherPath)) != 0 {
		t.Error("cookie path prefix crossed segment boundary")
	}
	child, _ := url.Parse("https://attacker.example.com/account/settings")
	if len(cookiesForUpstreamURL(root, child)) != 1 {
		t.Error("valid path cookie missing")
	}
}

func TestStoredCookieScopeAndPermissions(t *testing.T) {
	root := t.TempDir()
	saveStoredCookiesLocked(root, []storedCookie{{Name: "legacy", Value: "x", Domain: "com", Path: "/"}})
	if got := loadStoredCookies(root); len(got) != 0 {
		t.Fatal("legacy public-suffix cookie survived upgrade")
	}
	p := projectBrowserPaths(root)
	if err := os.Chmod(p.CookiesFile, 0644); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse("https://example.com/")
	storeUpstreamCookies(root, u, []*http.Cookie{{Name: "session", Value: "x"}})
	if st, err := os.Stat(p.CookiesFile); err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("cookie file permissions not protected: %v %v", st, err)
	}
}

func TestProxyBlocksLANBeforeConnecting(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer up.Close()
	h, prefix, _ := proxyTestHandler(t)
	cfg := defaultBrowserSettings()
	cfg.AllowLocalNetwork = false
	saveBrowserSettings(projectRoot, cfg)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, prefix+"?u="+url.QueryEscape(up.URL), nil))
	if w.Code != http.StatusBadGateway || hits.Load() != 0 {
		t.Fatalf("LAN restriction bypassed: status=%d hits=%d", w.Code, hits.Load())
	}
}

func TestProxyNonLinkLocalMetadataAndSharedAddresses(t *testing.T) {
	for _, allowLAN := range []bool{false, true} {
		for _, addr := range []string{"100.100.100.200", "::ffff:100.100.100.200", "fd00:ec2::254"} {
			if blocked, _ := isBlockedUpstreamIP(net.ParseIP(addr), 80, allowLAN); !blocked {
				t.Errorf("metadata %s allowed with LAN=%v", addr, allowLAN)
			}
		}
		for _, addr := range []string{"100.64.0.1", "100.127.255.254"} {
			if blocked, _ := isBlockedUpstreamIP(net.ParseIP(addr), 80, allowLAN); blocked == allowLAN {
				t.Errorf("shared address %s did not respect LAN setting", addr)
			}
		}
	}
}

func TestProxyDoesNotCompleteTruncatedStreams(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		if r.URL.Path == "/known" {
			w.Header().Set("Content-Length", "25165825")
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		chunk := strings.Repeat("x", 1024*1024)
		for i := 0; i < 25; i++ {
			if _, err := io.WriteString(w, chunk); err != nil {
				return
			}
		}
	}))
	defer up.Close()
	h, prefix, _ := proxyTestHandler(t)
	proxy := httptest.NewServer(h)
	defer proxy.Close()
	for _, path := range []string{"/known", "/chunked"} {
		resp, err := proxy.Client().Get(proxy.URL + prefix + "?u=" + url.QueryEscape(up.URL+path))
		if err != nil {
			if path == "/known" {
				t.Fatal(err)
			}
			continue
		}
		_, readErr := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if path == "/known" && resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("known oversized stream status=%d", resp.StatusCode)
		}
		if path == "/chunked" && readErr == nil {
			t.Fatal("truncated stream reported successful completion")
		}
	}
}
