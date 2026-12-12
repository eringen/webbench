package main

import (
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStartupRejectsBeforeRuntimePreparation(t *testing.T) {
	if root := os.Getenv("WEBBENCH_STARTUP_TEST"); root != "" {
		flag.CommandLine = flag.NewFlagSet("webbench", flag.ExitOnError)
		os.Args = []string{"webbench", "-addr", "0.0.0.0:8080", "-project", root, "-allow-root"}
		main()
		return
	}
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestStartupRejectsBeforeRuntimePreparation$")
	cmd.Env = append(os.Environ(), "WEBBENCH_STARTUP_TEST="+root)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "refusing plaintext HTTP") {
		t.Fatalf("expected startup rejection, got %v: %s", err, out)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("rejected startup changed project files: %v %v", entries, err)
	}
}

func TestSessionCapacityAndExpiry(t *testing.T) {
	authMu.Lock()
	old := authSessions
	authSessions = make(map[string]*AuthSession)
	authMu.Unlock()
	t.Cleanup(func() { authMu.Lock(); authSessions = old; authMu.Unlock() })
	owner := mustTestOwnerUser(t)
	var first *AuthSession
	for i := 0; i < maxAuthSessions; i++ {
		s, err := createAuthSession(owner)
		if err != nil {
			t.Fatal(err)
		}
		defer s.cancel()
		if i == 0 {
			first = s
		}
	}
	if _, err := createAuthSession(owner); err == nil {
		t.Fatal("session capacity not enforced")
	}
	authMu.Lock()
	first.ExpiresAt = time.Now().Add(-time.Second)
	authMu.Unlock()
	s, err := createAuthSession(owner)
	if err != nil {
		t.Fatalf("expired session did not release capacity: %v", err)
	}
	defer s.cancel()
	select {
	case <-first.ctx.Done():
	default:
		t.Error("expired session resources not canceled")
	}
}

func TestRateLimiterAtCapacity(t *testing.T) {
	authMu.Lock()
	oldIP, oldUser := ipFailBuckets, usrFailBuckets
	ipFailBuckets, usrFailBuckets = map[string]*failBucket{}, map[string]*failBucket{}
	for i := 0; i < maxRateBuckets; i++ {
		key := strconv.Itoa(i)
		ipFailBuckets[key] = &failBucket{count: 1, windowStart: time.Now()}
		usrFailBuckets[key] = &failBucket{count: 1, windowStart: time.Now()}
	}
	authMu.Unlock()
	t.Cleanup(func() { authMu.Lock(); ipFailBuckets, usrFailBuckets = oldIP, oldUser; authMu.Unlock() })
	if reserveAuthAttempt("new-ip", "new-user") {
		t.Error("new identities must fail closed when counters are full")
	}
	if reserveAuthAttempt("0", "new-user") {
		t.Error("reservation must fail if either counter cannot be recorded")
	}
	for i := 1; i < maxFailedAttempts; i++ {
		if !reserveAuthAttempt("0", "0") {
			t.Fatal("existing counters must work at capacity")
		}
	}
	if reserveAuthAttempt("0", "0") {
		t.Error("existing counters stopped counting at capacity")
	}
	authMu.Lock()
	ipFailBuckets["1"].windowStart = time.Now().Add(-2 * rateLimitWindow)
	usrFailBuckets["1"].windowStart = time.Now().Add(-2 * rateLimitWindow)
	authMu.Unlock()
	if !reserveAuthAttempt("new-ip", "new-user") {
		t.Error("expired counters must release capacity")
	}
}

func TestTrustedLoopbackProxyRequiresHTTPS(t *testing.T) {
	old := trustedProxyNets
	t.Cleanup(func() { trustedProxyNets = old })
	if err := configureTrustedProxies("127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	for _, proto := range []string{"", "http", "https"} {
		r := loopbackReq(http.MethodGet, "/", "")
		r.Header.Set("X-Forwarded-Proto", proto)
		if got := isAllowedTransport(r); got != (proto == "https") {
			t.Errorf("forwarded %q allowed=%v", proto, got)
		}
	}
	trustedProxyNets = nil
	if !isAllowedTransport(loopbackReq(http.MethodGet, "/", "")) {
		t.Error("direct local HTTP must still work")
	}
}

func TestLoginBodyLimitBeforeVerification(t *testing.T) {
	mux := http.NewServeMux()
	mountAuthEndpoints(mux, "")
	r := loopbackReq(http.MethodPost, "/api/auth/login", "username="+strings.Repeat("x", 20*1024))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://127.0.0.1:8080")
	r.Header.Set(csrfHeaderName, strings.Repeat("a", 64))
	r.AddCookie(&http.Cookie{Name: loginCSRFCookieName, Value: strings.Repeat("a", 64)})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized login status=%d, want 413", w.Code)
	}
}

func TestLoginCSRFTemplateRejectsNonHexCookie(t *testing.T) {
	r := loopbackReq(http.MethodGet, "/", "")
	r.AddCookie(&http.Cookie{Name: loginCSRFCookieName, Value: "<script>" + strings.Repeat("a", 56)})
	w := httptest.NewRecorder()
	serveLoginPageWithCSRF(w, r, []byte(csrfMetaPlaceholder))
	if strings.Contains(w.Body.String(), "<script>") {
		t.Fatal("untrusted cookie inserted into login HTML")
	}
}

func TestLoginDoesNotAcceptCredentialsInURL(t *testing.T) {
	old := credentialVerifier
	defer func() { credentialVerifier = old }()
	called := false
	credentialVerifier = func(username, password string) (*user.User, error) { called = true; return nil, fmt.Errorf("rejected") }
	mux := http.NewServeMux()
	mountAuthEndpoints(mux, "")
	r := loopbackReq(http.MethodPost, "/api/auth/login?username=owner&password=secret", "")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://127.0.0.1:8080")
	r.Header.Set(csrfHeaderName, strings.Repeat("a", 64))
	r.AddCookie(&http.Cookie{Name: loginCSRFCookieName, Value: strings.Repeat("a", 64)})
	mux.ServeHTTP(httptest.NewRecorder(), r)
	if called {
		t.Fatal("credentials in URL reached verifier")
	}
}

func BenchmarkSessionLookup(b *testing.B) {
	for _, size := range []int{1, 128} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			authMu.Lock()
			old := authSessions
			authSessions = map[string]*AuthSession{}
			for i := 0; i < size; i++ {
				token := fmt.Sprintf("%064x", i)
				authSessions[token] = &AuthSession{Token: token, UID: strconv.Itoa(os.Geteuid()), CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
			}
			authMu.Unlock()
			b.Cleanup(func() { authMu.Lock(); authSessions = old; authMu.Unlock() })
			token := fmt.Sprintf("%064x", size-1)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if lookupSession(token, false) == nil {
					b.Fatal("missing session")
				}
			}
		})
	}
}
