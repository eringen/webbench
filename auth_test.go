package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func loopbackReq(method, target, body string) *http.Request {
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, reader)
	req.RemoteAddr = "127.0.0.1:41000"
	req.Host = "127.0.0.1:8080"
	return req
}

func fetchPreLoginCSRF(t *testing.T, handler http.Handler) (*http.Cookie, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, loopbackReq(http.MethodGet, "/", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / login page status = %d", rec.Code)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == loginCSRFCookieName {
			return c, c.Value
		}
	}
	t.Fatalf("missing pre-login CSRF cookie")
	return nil, ""
}

func TestAuthGateBlocksAllDesktopAndOperationsWithoutLogin(t *testing.T) {
	tmpDir := t.TempDir()
	handler := newHandler(filepath.Join(tmpDir, "filesystem.md"), "")

	recRoot := httptest.NewRecorder()
	handler.ServeHTTP(recRoot, loopbackReq(http.MethodGet, "/", ""))
	rootHTML := recRoot.Body.String()
	if !strings.Contains(rootHTML, "System Authentication Required") {
		t.Fatalf("expected login page on unauthenticated GET /")
	}
	for _, forbidden := range []string{`receiver="desktop"`, `receiver="windows"`, `wb.js`, `Fish Shell`} {
		if strings.Contains(rootHTML, forbidden) {
			t.Fatalf("unauthenticated GET / leaked desktop content %q", forbidden)
		}
	}

	protected := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/wb.js"},
		{http.MethodGet, "/filesystem.md"},
		{http.MethodGet, "/api/desktop"},
		{http.MethodGet, "/api/mem"},
		{http.MethodPost, "/api/rescan"},
		{http.MethodGet, "/api/open?path=Apps"},
		{http.MethodGet, "/api/drawer?path=Apps"},
		{http.MethodGet, "/api/info?path=Apps"},
		{http.MethodGet, "/api/win?kind=shell"},
		{http.MethodGet, "/api/dir?path=/"},
		{http.MethodGet, "/api/file?path=/etc/hosts"},
		{http.MethodPost, "/api/fs/op?op=mkdir&path=/tmp&name=nope"},
		{http.MethodGet, "/api/shell/stream?id=w1"},
		{http.MethodPost, "/api/shell/input?id=w1"},
		{http.MethodPost, "/api/shell/action?id=w1&op=int"},
		{http.MethodGet, "/api/apps/sysmon"},
		{http.MethodPost, "/api/apps/gadtools/submit"},
	}

	for _, tc := range protected {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, loopbackReq(tc.method, tc.path, ""))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s expected 401, got %d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestSecurityFindings1To6(t *testing.T) {
	tmpDir := t.TempDir()
	fsPath := filepath.Join(tmpDir, "filesystem.md")
	handler := newHandler(fsPath, "")
	owner := mustTestOwnerUser(t)

	origVerifier := credentialVerifier
	t.Cleanup(func() {
		credentialVerifier = origVerifier
		_ = configureTrustedProxies("")
		authMu.Lock()
		ipFailBuckets = map[string]*failBucket{}
		usrFailBuckets = map[string]*failBucket{}
		authMu.Unlock()
	})

	// --- Finding 1: Non-owner UID must NEVER be allowed to log in and inherit server privileges ---
	credentialVerifier = func(username, password string) (*user.User, error) {
		if username == "otheruser" && password == "otherpass" {
			return &user.User{Username: "otheruser", Uid: "99999", Gid: "99999", HomeDir: tmpDir}, nil
		}
		if username == owner.Username && password == "owner-pass!" {
			return owner, nil
		}
		return nil, fmt.Errorf("invalid")
	}

	csrfCookie, csrfTok := fetchPreLoginCSRF(t, handler)
	otherForm := url.Values{"username": {"otheruser"}, "password": {"otherpass"}, "csrf_token": {csrfTok}}
	reqOther := loopbackReq(http.MethodPost, "/api/auth/login", otherForm.Encode())
	reqOther.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqOther.Header.Set("Origin", "http://127.0.0.1:8080")
	reqOther.Header.Set(csrfHeaderName, csrfTok)
	reqOther.AddCookie(csrfCookie)
	recOther := httptest.NewRecorder()
	handler.ServeHTTP(recOther, reqOther)
	if recOther.Code != http.StatusUnauthorized {
		t.Fatalf("Finding 1: expected non-owner UID login to be rejected (401), got %d", recOther.Code)
	}

	// Valid service-owner login succeeds and issues session + session-bound CSRF in index.html
	okForm := url.Values{"username": {owner.Username}, "password": {"owner-pass!"}, "csrf_token": {csrfTok}}
	reqOK := loopbackReq(http.MethodPost, "/api/auth/login", okForm.Encode())
	reqOK.RemoteAddr = "127.0.0.1:41010"
	reqOK.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqOK.Header.Set("Origin", "http://127.0.0.1:8080")
	reqOK.Header.Set(csrfHeaderName, csrfTok)
	reqOK.AddCookie(csrfCookie)
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("owner login failed: %d %s", recOK.Code, recOK.Body.String())
	}
	var sessCookie *http.Cookie
	for _, c := range recOK.Result().Cookies() {
		if c.Name == sessionCookieName && c.Value != "" {
			sessCookie = c
		}
	}
	if sessCookie == nil || !sessCookie.HttpOnly || sessCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("invalid session cookie: %+v", sessCookie)
	}
	sessObj := lookupSession(sessCookie.Value, false)
	if sessObj == nil || len(sessObj.CSRFToken) != 64 {
		t.Fatalf("missing session CSRF token")
	}
	t.Cleanup(func() { destroySession(sessCookie.Value) })

	// --- Finding 3: Require POST for mutations, validate full scheme+host+port Origin, require CSRF ---
	for _, getMut := range []string{"/api/rescan", "/api/shell/action?id=w1&op=int", "/api/apps/gadtools/submit"} {
		r := loopbackReq(http.MethodGet, getMut, "")
		r.AddCookie(sessCookie)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("Finding 3: expected 405 on GET %s, got %d", getMut, w.Code)
		}
	}
	// Legacy /api/shell?cmd=... must NOT execute commands
	rLegacy := loopbackReq(http.MethodGet, "/api/shell?cmd=id", "")
	rLegacy.AddCookie(sessCookie)
	wLegacy := httptest.NewRecorder()
	handler.ServeHTTP(wLegacy, rLegacy)
	if wLegacy.Code == http.StatusOK && strings.Contains(wLegacy.Body.String(), "uid=") {
		t.Fatalf("Finding 3: legacy GET /api/shell executed command!")
	}

	// Scheme mismatch in Origin (https:// against http://) -> 403
	rWrongScheme := loopbackReq(http.MethodPost, "/api/rescan", "")
	rWrongScheme.AddCookie(sessCookie)
	rWrongScheme.Header.Set("Origin", "https://127.0.0.1:8080")
	rWrongScheme.Header.Set(csrfHeaderName, sessObj.CSRFToken)
	wWrongScheme := httptest.NewRecorder()
	handler.ServeHTTP(wWrongScheme, rWrongScheme)
	if wWrongScheme.Code != http.StatusForbidden {
		t.Fatalf("Finding 3: expected 403 on scheme-mismatched Origin, got %d", wWrongScheme.Code)
	}

	// Missing X-Webbench-CSRF token -> 403
	rNoCSRF := loopbackReq(http.MethodPost, "/api/rescan", "")
	rNoCSRF.AddCookie(sessCookie)
	rNoCSRF.Header.Set("Origin", "http://127.0.0.1:8080")
	wNoCSRF := httptest.NewRecorder()
	handler.ServeHTTP(wNoCSRF, rNoCSRF)
	if wNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("Finding 3: expected 403 when missing CSRF header, got %d", wNoCSRF.Code)
	}

	// --- Finding 4: Refuse remote plaintext & ignore spoofed X-Forwarded-Proto from untrusted peer ---
	if err := validateStartupSecurity("0.0.0.0:8080", false); err == nil {
		t.Fatalf("Finding 4: expected non-loopback plaintext bind to be refused")
	}
	if err := validateStartupSecurity("127.0.0.1:8080", false); err != nil {
		t.Fatalf("Finding 4: loopback HTTP should be allowed: %v", err)
	}
	if err := validateStartupSecurity("0.0.0.0:8443", true); err != nil {
		t.Fatalf("Finding 4: non-loopback HTTPS should be allowed: %v", err)
	}
	rRemoteSpoof := loopbackReq(http.MethodGet, "/api/desktop", "")
	rRemoteSpoof.RemoteAddr = "198.51.100.77:55123"
	rRemoteSpoof.Header.Set("X-Forwarded-Proto", "https")
	rRemoteSpoof.AddCookie(sessCookie)
	wRemoteSpoof := httptest.NewRecorder()
	handler.ServeHTTP(wRemoteSpoof, rRemoteSpoof)
	if wRemoteSpoof.Code != http.StatusForbidden {
		t.Fatalf("Finding 4: expected 403 for untrusted remote plaintext with spoofed X-Forwarded-Proto, got %d", wRemoteSpoof.Code)
	}

	// --- Finding 2 & Finding 6: Terminal session isolation + stream termination on session expiry ---
	sessA, err := createAuthSession(owner)
	if err != nil {
		t.Fatal(err)
	}
	sessB, err := createAuthSession(owner)
	if err != nil {
		t.Fatal(err)
	}
	defer destroySession(sessA.Token)
	defer destroySession(sessB.Token)

	ptyA, err := getOrStartShellSession(sessA, "shared-id", tmpDir, fsPath)
	if err != nil {
		t.Fatal(err)
	}
	ptyB, err := getOrStartShellSession(sessB, "shared-id", tmpDir, fsPath)
	if err != nil {
		t.Fatal(err)
	}
	if ptyA == ptyB {
		t.Fatalf("Finding 2: distinct auth sessions shared the same PTY instance!")
	}
	_ = ptyA.WriteInput([]byte("echo ONLY_IN_SESSION_A_991\r"))
	time.Sleep(150 * time.Millisecond)
	if strings.Contains(ptyB.snapshot().HTML, "ONLY_IN_SESSION_A_991") {
		t.Fatalf("Finding 2: terminal output leaked from session A into session B!")
	}

	// Start live SSE stream on sessA, then revoke/expire sessA -> stream MUST close & ptyB MUST survive!
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		reqStream := loopbackReq(http.MethodGet, "/api/shell/stream?id=shared-id", "")
		reqStream.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessA.Token})
		handler.ServeHTTP(httptest.NewRecorder(), reqStream)
	}()
	time.Sleep(100 * time.Millisecond)
	destroySession(sessA.Token)

	select {
	case <-streamDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("Finding 6: SSE terminal stream remained open after session revocation/expiry!")
	}

	ptyB.mu.Lock()
	bAlive := ptyB.alive
	ptyB.mu.Unlock()
	if !bAlive {
		t.Fatalf("Finding 2: revoking session A killed session B's terminal!")
	}

	// --- Finding 5: Concurrent login attempts reserved atomically + concurrency cap ---
	var activeConcur, maxSeenConcur, totalCalls int32
	credentialVerifier = func(username, password string) (*user.User, error) {
		cur := atomic.AddInt32(&activeConcur, 1)
		for {
			prev := atomic.LoadInt32(&maxSeenConcur)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxSeenConcur, prev, cur) {
				break
			}
		}
		atomic.AddInt32(&totalCalls, 1)
		time.Sleep(80 * time.Millisecond)
		atomic.AddInt32(&activeConcur, -1)
		return nil, fmt.Errorf("bad")
	}

	var wg sync.WaitGroup
	var count429 int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			f := url.Values{"username": {"floodtarget"}, "password": {"bad"}, "csrf_token": {csrfTok}}
			r := loopbackReq(http.MethodPost, "/api/auth/login", f.Encode())
			// Even across rotating IPs, per-account atomic reservation caps at maxFailedAttempts (5)!
			r.RemoteAddr = fmt.Sprintf("127.0.0.1:%d", 50000+idx)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", "http://127.0.0.1:8080")
			r.Header.Set(csrfHeaderName, csrfTok)
			r.AddCookie(csrfCookie)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code == http.StatusTooManyRequests {
				atomic.AddInt32(&count429, 1)
			}
		}(i)
	}
	wg.Wait()

	if gotCalls := atomic.LoadInt32(&totalCalls); gotCalls > maxFailedAttempts {
		t.Fatalf("Finding 5: expected at most %d verifier calls under concurrency, got %d", maxFailedAttempts, gotCalls)
	}
	if maxC := atomic.LoadInt32(&maxSeenConcur); maxC > maxConcurrentAuths {
		t.Fatalf("Finding 5: expected concurrency <= %d, got %d", maxConcurrentAuths, maxC)
	}
	if atomic.LoadInt32(&count429) < 7 {
		t.Fatalf("Finding 5: expected excess concurrent requests to receive 429, got %d", count429)
	}
}
