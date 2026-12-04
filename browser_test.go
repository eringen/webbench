package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserURLNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://example.com", "https://example.com"},
		{"http://127.0.0.1:3000", "http://127.0.0.1:3000"},
		{"example.org/test", "https://example.org/test"},
		{"localhost:8080", "http://localhost:8080"},
		{"127.0.0.1:9090", "http://127.0.0.1:9090"},
		{"file:///etc/passwd", ""},
		{"javascript:alert(1)", ""},
		{"data:text/html,hi", ""},
	}
	for _, tc := range cases {
		if got := normalizeBrowserURL(tc.in); got != tc.want {
			t.Errorf("normalizeBrowserURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestProxyBrowserHTMLAndCSSRewriting(t *testing.T) {
	base, _ := url.Parse("https://example.com/docs/index.html")
	cfg := defaultBrowserSettings()
	raw := []byte(`<html><head><meta http-equiv="Content-Security-Policy" content="frame-ancestors 'none'"><link rel="stylesheet" href="/app.css"></head><body><a href="page2.html" target="_blank">Next</a><img src="/logo.png"><style>body{background:url(/bg.png)}</style></body></html>`)
	got := string(rewriteHTMLDocument(raw, "/api/proxy/tok123", base, cfg))

	for _, want := range []string{
		`/api/proxy/tok123?u=https%3A%2F%2Fexample.com%2Fapp.css`,
		`/api/proxy/tok123?u=https%3A%2F%2Fexample.com%2Fdocs%2Fpage2.html`,
		`/api/proxy/tok123?u=https%3A%2F%2Fexample.com%2Flogo.png`,
		`/api/proxy/tok123?u=https%3A%2F%2Fexample.com%2Fbg.png`,
		`target="_self"`,
		`wb-proxy-nav`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rewritten HTML missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "frame-ancestors") {
		t.Errorf("expected upstream CSP meta tag to be stripped:\n%s", got)
	}

	// Disabling JS strips scripts and omits shim
	cfg.AllowJS = false
	noJS := string(rewriteHTMLDocument([]byte(`<html><head><script>alert(1)</script></head><body>ok</body></html>`), "/api/proxy/tok123", base, cfg))
	if strings.Contains(noJS, "alert(1)") || strings.Contains(noJS, "wb-proxy-nav") {
		t.Fatalf("expected JS stripped when AllowJS=false, got:\n%s", noJS)
	}
}

func TestProxyBrowserIsolatedCookiesSettingsAndClearData(t *testing.T) {
	origRoot := projectRoot
	tmpRoot := t.TempDir()
	projectRoot = tmpRoot
	t.Cleanup(func() { projectRoot = origRoot })

	// 1. Server-side isolated cookie jar stores & matches cookies strictly under ./browser/data/cookies.json
	u, _ := url.Parse("https://app.internal.lan/dashboard")
	storeUpstreamCookies(tmpRoot, u, []*http.Cookie{
		{Name: "sid", Value: "secret-123", Path: "/", HttpOnly: true, Secure: true},
		{Name: "evil", Value: "x", Domain: "other.com"},
	})
	if !fileExists(filepath.Join(tmpRoot, "browser", "data", "cookies.json")) {
		t.Fatal("expected isolated cookies.json under ./browser/data/")
	}
	gotCookies := cookiesForUpstreamURL(tmpRoot, u)
	if len(gotCookies) != 1 || gotCookies[0].Name != "sid" || gotCookies[0].Value != "secret-123" {
		t.Fatalf("unexpected matched cookies: %+v", gotCookies)
	}
	// HTTP URL must not receive Secure cookie
	httpURL, _ := url.Parse("http://app.internal.lan/dashboard")
	if len(cookiesForUpstreamURL(tmpRoot, httpURL)) != 0 {
		t.Fatal("Secure cookie leaked to plaintext HTTP URL")
	}

	// 2. Settings persist independently in ./browser/config/settings.json
	fsPath := filepath.Join(tmpRoot, "filesystem.md")
	handler := withTestAuth(t, newHandler(fsPath, ""))
	postSet := httptest.NewRequest(http.MethodPost, "/api/browser/settings", strings.NewReader(`{"homepage":"https://nixos.org","userAgent":"CustomUA","allowJS":false,"loadImages":true,"insecureTLS":true}`))
	recSet := httptest.NewRecorder()
	handler.ServeHTTP(recSet, postSet)
	if recSet.Code != http.StatusOK {
		t.Fatalf("POST /api/browser/settings failed: %d %s", recSet.Code, recSet.Body.String())
	}
	var saved browserSettings
	if err := json.Unmarshal(recSet.Body.Bytes(), &saved); err != nil || saved.Homepage != "https://nixos.org" || !saved.InsecureTLS || saved.AllowJS {
		t.Fatalf("unexpected saved settings: %+v (%v)", saved, err)
	}

	// 3. App render uses opaque sandboxed iframe (NO allow-same-origin!)
	recApp := httptest.NewRecorder()
	handler.ServeHTTP(recApp, httptest.NewRequest(http.MethodGet, "/api/apps/wbbrowser", nil))
	if recApp.Code != http.StatusOK {
		t.Fatalf("GET /api/apps/wbbrowser status = %d", recApp.Code)
	}
	body := recApp.Body.String()
	if !strings.Contains(body, `data-br-frame`) || !strings.Contains(body, `data-br-devtools`) || !strings.Contains(body, `data-br-act="devtools"`) || !strings.Contains(body, `data-br-act="traffic"`) || !strings.Contains(body, `/api/proxy/`) || strings.Contains(body, "allow-same-origin") {
		t.Fatalf("expected isolated sandboxed iframe with DevTools & Proxy Log and without allow-same-origin:\n%s", body)
	}
	// GET /api/browser/settings includes isolated cookieList for DevTools Storage tab
	recGetSet := httptest.NewRecorder()
	handler.ServeHTTP(recGetSet, httptest.NewRequest(http.MethodGet, "/api/browser/settings", nil))
	if recGetSet.Code != http.StatusOK || !strings.Contains(recGetSet.Body.String(), `"cookieList"`) {
		t.Fatalf("expected cookieList in GET /api/browser/settings: %d %s", recGetSet.Code, recGetSet.Body.String())
	}

	// Proxy traffic log API records and clears per-session entries
	recTraf := httptest.NewRecorder()
	handler.ServeHTTP(recTraf, httptest.NewRequest(http.MethodGet, "/api/browser/traffic", nil))
	if recTraf.Code != http.StatusOK || !strings.Contains(recTraf.Body.String(), `"entries"`) {
		t.Fatalf("GET /api/browser/traffic failed: %d %s", recTraf.Code, recTraf.Body.String())
	}
	recClrTraf := httptest.NewRecorder()
	handler.ServeHTTP(recClrTraf, httptest.NewRequest(http.MethodPost, "/api/browser/action?op=clear-traffic", nil))
	if recClrTraf.Code != http.StatusOK {
		t.Fatalf("POST /api/browser/action?op=clear-traffic failed: %d %s", recClrTraf.Code, recClrTraf.Body.String())
	}

	// Chromium app is registered alongside WBBrowser
	recChr := httptest.NewRecorder()
	handler.ServeHTTP(recChr, httptest.NewRequest(http.MethodGet, "/api/apps/chromium", nil))
	if recChr.Code != http.StatusOK || !strings.Contains(recChr.Body.String(), `data-chr-canvas`) {
		t.Fatalf("GET /api/apps/chromium status = %d", recChr.Code)
	}

	// 4. Invalid proxy token is rejected
	rawHandler := newHandler(fsPath, "")
	recBadTok := httptest.NewRecorder()
	rawHandler.ServeHTTP(recBadTok, httptest.NewRequest(http.MethodGet, "/api/proxy/invalidtoken?u=https://example.com", nil))
	if recBadTok.Code != http.StatusUnauthorized && recBadTok.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 for invalid proxy token, got %d", recBadTok.Code)
	}

	// 5. Clear Data wipes cookies.json and state.json while preserving settings.json
	saveBrowserState(tmpRoot, browserState{LastURL: "https://nixos.org"})
	recClear := httptest.NewRecorder()
	handler.ServeHTTP(recClear, httptest.NewRequest(http.MethodPost, "/api/browser/action?id=test&op=clear-data", nil))
	if recClear.Code != http.StatusOK {
		t.Fatalf("clear-data failed: %d %s", recClear.Code, recClear.Body.String())
	}
	if countStoredCookies(tmpRoot) != 0 || loadBrowserState(tmpRoot).LastURL != "" {
		t.Fatal("expected cookies and state to be cleared")
	}
	if loadBrowserSettings(tmpRoot).Homepage != "https://nixos.org" {
		t.Fatal("clear-data should preserve ./browser/config/settings.json")
	}
}

func TestProxyBrowserSSRFAndHostIsolation(t *testing.T) {
	origPort := webbenchListenPort
	webbenchListenPort = 8443
	t.Cleanup(func() { webbenchListenPort = origPort })

	// Default (allowLocalNet=false): blocks loopback, private LAN, metadata, unspecified; allows public IP
	for _, ipStr := range []string{"127.0.0.1", "::1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "0.0.0.0"} {
		if blocked, _ := isBlockedUpstreamIP(net.ParseIP(ipStr), 80, false); !blocked {
			t.Errorf("expected %s to be blocked when allowLocalNet=false", ipStr)
		}
	}
	if blocked, reason := isBlockedUpstreamIP(net.ParseIP("93.184.216.34"), 443, false); blocked {
		t.Errorf("expected public IP allowed, got blocked: %s", reason)
	}

	// Even with allowLocalNet=true: metadata (169.254.169.254) and Webbench's own port (127.0.0.1:8443) stay blocked!
	if blocked, _ := isBlockedUpstreamIP(net.ParseIP("169.254.169.254"), 80, true); !blocked {
		t.Error("metadata IP must ALWAYS be blocked")
	}
	if blocked, _ := isBlockedUpstreamIP(net.ParseIP("127.0.0.1"), 8443, true); !blocked {
		t.Error("Webbench own listener port must ALWAYS be blocked")
	}
	if blocked, reason := isBlockedUpstreamIP(net.ParseIP("192.168.1.1"), 443, true); blocked {
		t.Errorf("expected LAN router allowed when allowLocalNet=true, got: %s", reason)
	}
}
