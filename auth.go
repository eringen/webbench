package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"webbench/pkg/wbui"
)

const (
	sessionCookieName   = "wb_session"
	loginCSRFCookieName = "wb_login_csrf"
	csrfHeaderName      = "X-Webbench-CSRF"
	csrfMetaPlaceholder = "__WB_CSRF_TOKEN__"

	sessionIdleTTL     = 12 * time.Hour
	sessionMaxTTL      = 24 * time.Hour
	maxFailedAttempts  = 5
	rateLimitWindow    = 1 * time.Minute
	maxRateBuckets     = 4096
	maxConcurrentAuths = 2
	maxAuthSessions    = 128
)

type authCtxKey struct{}

var validUsernameRe = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,63}$`)

type AuthSession struct {
	Token     string
	CSRFToken string
	Username  string
	UID       string
	HomeDir   string
	CreatedAt time.Time
	ExpiresAt time.Time
	ctx       context.Context
	cancel    context.CancelFunc
}

func (s *AuthSession) Done() <-chan struct{} {
	if s == nil || s.ctx == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return s.ctx.Done()
}

type failBucket struct {
	count       int
	windowStart time.Time
}

var (
	authMu         sync.Mutex
	authSessions   = map[string]*AuthSession{}
	ipFailBuckets  = map[string]*failBucket{}
	usrFailBuckets = map[string]*failBucket{}

	authVerifySem = make(chan struct{}, maxConcurrentAuths)

	allowedUsername  string
	allowRootService bool
	trustedProxyNets []*net.IPNet

	// Swappable in unit tests while defaulting to real host OS credential verification.
	credentialVerifier = verifySystemCredentials
)

func init() {
	go reapExpiredSessionsLoop()
}

func reapExpiredSessionsLoop() {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		reapExpiredSessions(time.Now())
	}
}

func reapExpiredSessions(now time.Time) {
	var expiredTokens []string
	authMu.Lock()
	for tok, s := range authSessions {
		if now.After(s.ExpiresAt) || now.Sub(s.CreatedAt) > sessionMaxTTL {
			delete(authSessions, tok)
			if s.cancel != nil {
				s.cancel()
			}
			expiredTokens = append(expiredTokens, tok)
		}
	}
	authMu.Unlock()

	for _, tok := range expiredTokens {
		closeShellSessionsForOwner(tok)
		closeBrowserSessionsForOwner(tok)
		closeChromiumSessionsForOwner(tok)
	}
}

func configureTrustedProxies(spec string) error {
	trustedProxyNets = nil
	for _, raw := range strings.Split(spec, ",") {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			_, cidr, err := net.ParseCIDR(entry)
			if err != nil {
				return fmt.Errorf("invalid trusted proxy CIDR %q: %w", entry, err)
			}
			trustedProxyNets = append(trustedProxyNets, cidr)
			continue
		}
		ip := net.ParseIP(entry)
		if ip == nil {
			return fmt.Errorf("invalid trusted proxy IP %q", entry)
		}
		bits := 32
		if ip.To4() == nil {
			bits = 128
		}
		trustedProxyNets = append(trustedProxyNets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return nil
}

func isTrustedProxyIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range trustedProxyNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func validateStartupSecurity(listenAddr string, tlsEnabled bool) error {
	if os.Geteuid() == 0 && !allowRootService {
		return fmt.Errorf("refusing to run as root (UID 0) without explicit -allow-root flag")
	}
	if !tlsEnabled && !isLoopbackListenAddr(listenAddr) && len(trustedProxyNets) == 0 {
		return fmt.Errorf("refusing plaintext HTTP on non-loopback address %q: pass -https, -tls-cert/-tls-key, or explicit -trusted-proxies", listenAddr)
	}
	return nil
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isAuthorizedServiceOwner enforces Finding 1: an OS account may only log in if its UID
// matches the effective UID of the Webbench server process (and -allow-user if specified),
// preventing privilege escalation if Webbench runs under a privileged or different account.
func isAuthorizedServiceOwner(u *user.User) bool {
	if u == nil {
		return false
	}
	procUID := strconv.Itoa(os.Geteuid())
	if u.Uid != procUID {
		return false
	}
	if allowedUsername != "" && u.Username != allowedUsername {
		return false
	}
	return true
}

// verifySystemCredentials confirms username & password against the real host OS
// and verifies the account owns this Webbench process.
func verifySystemCredentials(username, password string) (*user.User, error) {
	username = strings.TrimSpace(username)
	if !validUsernameRe.MatchString(username) || password == "" {
		return nil, fmt.Errorf("invalid credentials")
	}

	sysUser, err := user.Lookup(username)
	if err != nil || !isAuthorizedServiceOwner(sysUser) {
		return nil, fmt.Errorf("authentication failed")
	}

	if runtime.GOOS == "darwin" {
		if err := verifyDarwinDSCL(username, password); err == nil {
			return sysUser, nil
		}
		if err := verifyUnixSuPTY(sysUser, password); err == nil {
			return sysUser, nil
		}
		return nil, fmt.Errorf("authentication failed")
	}

	if err := verifyUnixSuPTY(sysUser, password); err != nil {
		return nil, fmt.Errorf("authentication failed")
	}
	return sysUser, nil
}

func verifyDarwinDSCL(username, password string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	master, slave, _, err := openPTY(24, 80)
	if err != nil {
		return err
	}
	defer master.Close()

	cmd := exec.CommandContext(ctx, "/usr/bin/dscl", "/Local/Default", "-authonly", username)
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		return err
	}
	_ = slave.Close()

	if err := feedPTYPasswordPrompt(ctx, master, password); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	return cmd.Wait()
}

func verifyUnixSuPTY(sysUser *user.User, password string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	suBin := findSuBinary()
	if suBin == "" {
		return fmt.Errorf("su binary not found")
	}

	master, slave, _, err := openPTY(24, 80)
	if err != nil {
		return err
	}
	defer master.Close()

	const okToken = "__WB_AUTH_OK__"
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(ctx, suBin, sysUser.Username, "-c", "/bin/echo "+okToken)
	} else {
		cmd = exec.CommandContext(ctx, suBin, "-s", "/bin/sh", sysUser.Username, "-c", "printf "+okToken)
	}
	cmd.Env = []string{"LC_ALL=C", "LANG=C", "TERM=dumb", "PATH=/run/current-system/sw/bin:/usr/bin:/bin"}
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave

	attr := &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if os.Geteuid() == 0 {
		// When running as root (-allow-root), run su from nobody (65534) so PAM always demands root's password.
		attr.Credential = &syscall.Credential{Uid: 65534, Gid: 65534}
	}
	cmd.SysProcAttr = attr

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		return err
	}
	_ = slave.Close()

	out, err := feedPTYPasswordAndCollect(ctx, master, password)
	waitErr := cmd.Wait()
	if err != nil || waitErr != nil || !strings.Contains(out, okToken) {
		return fmt.Errorf("authentication rejected")
	}
	return nil
}

func findSuBinary() string {
	for _, p := range []string{"/run/wrappers/bin/su", "/bin/su", "/usr/bin/su"} {
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func feedPTYPasswordPrompt(ctx context.Context, master *os.File, password string) error {
	_, err := feedPTYPasswordAndCollect(ctx, master, password)
	return err
}

func feedPTYPasswordAndCollect(ctx context.Context, master *os.File, password string) (string, error) {
	type readRes struct {
		data []byte
		err  error
	}
	var transcript bytes.Buffer
	sent := false

	for {
		ch := make(chan readRes, 1)
		go func() {
			buf := make([]byte, 512)
			n, err := master.Read(buf)
			ch <- readRes{data: buf[:n], err: err}
		}()

		select {
		case <-ctx.Done():
			return transcript.String(), ctx.Err()
		case res := <-ch:
			if len(res.data) > 0 {
				transcript.Write(res.data)
				if !sent && strings.Contains(strings.ToLower(transcript.String()), "password:") {
					sent = true
					_, _ = master.Write([]byte(password + "\n"))
				}
			}
			if res.err != nil {
				if !sent {
					return transcript.String(), fmt.Errorf("password prompt not received")
				}
				return transcript.String(), nil
			}
		}
	}
}

/* ---------- Secure Session Store, CSRF & Atomic Rate Limiter ---------- */

func randomHexToken(nBytes int) (string, error) {
	raw := make([]byte, nBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func createAuthSession(u *user.User) (*AuthSession, error) {
	if !isAuthorizedServiceOwner(u) {
		return nil, fmt.Errorf("unauthorized service user")
	}
	tok, err := randomHexToken(32)
	if err != nil {
		return nil, err
	}
	csrf, err := randomHexToken(32)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	sess := &AuthSession{
		Token:     tok,
		CSRFToken: csrf,
		Username:  u.Username,
		UID:       u.Uid,
		HomeDir:   u.HomeDir,
		CreatedAt: now,
		ExpiresAt: now.Add(sessionIdleTTL),
		ctx:       ctx,
		cancel:    cancel,
	}
	reapExpiredSessions(now)
	authMu.Lock()
	if len(authSessions) >= maxAuthSessions {
		authMu.Unlock()
		cancel()
		return nil, fmt.Errorf("too many active sessions; log out an existing session")
	}
	authSessions[sess.Token] = sess
	authMu.Unlock()
	return sess, nil
}

func lookupSession(token string, touchIdle bool) *AuthSession {
	if len(token) != 64 {
		return nil
	}
	now := time.Now()
	var expiredTok string
	var found *AuthSession

	authMu.Lock()
	// Tokens contain 256 random bits; direct lookup avoids a linear scan under
	// the shared lock. CSRF comparisons remain constant-time.
	if s := authSessions[token]; s != nil {
		if now.After(s.ExpiresAt) || now.Sub(s.CreatedAt) > sessionMaxTTL {
			delete(authSessions, token)
			if s.cancel != nil {
				s.cancel()
			}
			expiredTok = token
		} else {
			if touchIdle {
				s.ExpiresAt = now.Add(sessionIdleTTL)
			}
			cp := *s
			found = &cp
		}
	}
	authMu.Unlock()

	if expiredTok != "" {
		closeShellSessionsForOwner(expiredTok)
		closeBrowserSessionsForOwner(expiredTok)
		closeChromiumSessionsForOwner(expiredTok)
	}
	if found != nil && found.UID != strconv.Itoa(os.Geteuid()) {
		destroySession(found.Token)
		return nil
	}
	return found
}

func currentSession(r *http.Request, touchIdle bool) *AuthSession {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return nil
	}
	return lookupSession(c.Value, touchIdle)
}

func isSessionValid(token string) bool {
	return lookupSession(token, false) != nil
}

func sessionFromRequest(r *http.Request) *AuthSession {
	if s, ok := r.Context().Value(authCtxKey{}).(*AuthSession); ok && s != nil {
		return s
	}
	return currentSession(r, false)
}

func destroySession(token string) {
	authMu.Lock()
	s := authSessions[token]
	delete(authSessions, token)
	authMu.Unlock()
	if s != nil && s.cancel != nil {
		s.cancel()
	}
	closeShellSessionsForOwner(token)
	closeBrowserSessionsForOwner(token)
	closeChromiumSessionsForOwner(token)
}

func remotePeerIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(strings.TrimSpace(host))
}

func clientIP(r *http.Request) string {
	peer := remotePeerIP(r)
	if peer != nil && isTrustedProxyIP(peer) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := net.ParseIP(strings.TrimSpace(parts[i]))
				if cand != nil && !isTrustedProxyIP(cand) {
					return cand.String()
				}
			}
		}
	}
	if peer != nil {
		return peer.String()
	}
	return r.RemoteAddr
}

// reserveAuthAttempt atomically checks and increments BOTH per-IP and per-account
// attempt counters BEFORE spawning any OS authentication process (Fixing Finding 5).
func reserveAuthAttempt(ip, username string) bool {
	now := time.Now()
	acctKey := strings.ToLower(strings.TrimSpace(username))

	authMu.Lock()
	defer authMu.Unlock()

	checkBucket := func(m map[string]*failBucket, key string) bool {
		if key == "" {
			return false
		}
		if b := m[key]; b != nil {
			if now.Sub(b.windowStart) < rateLimitWindow {
				return b.count < maxFailedAttempts
			}
			delete(m, key)
		}
		if len(m) >= maxRateBuckets {
			for k, b := range m {
				if now.Sub(b.windowStart) >= rateLimitWindow {
					delete(m, k)
				}
			}
		}
		return len(m) < maxRateBuckets
	}
	// Admission succeeds only when BOTH counters can be recorded. Existing
	// buckets still increment at capacity; new identities fail closed.
	if !checkBucket(ipFailBuckets, ip) || !checkBucket(usrFailBuckets, acctKey) {
		return false
	}
	incBucket := func(m map[string]*failBucket, key string) {
		if b := m[key]; b != nil {
			b.count++
		} else {
			m[key] = &failBucket{count: 1, windowStart: now}
		}
	}
	incBucket(ipFailBuckets, ip)
	incBucket(usrFailBuckets, acctKey)
	return true
}

func refundAuthAttemptOnSuccess(ip, username string) {
	acctKey := strings.ToLower(strings.TrimSpace(username))
	authMu.Lock()
	delete(ipFailBuckets, ip)
	if acctKey != "" {
		delete(usrFailBuckets, acctKey)
	}
	authMu.Unlock()
}

// isSecureRequest only trusts X-Forwarded-Proto when RemoteAddr belongs to an
// explicitly configured trusted proxy (Fixing Finding 4).
func isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	peer := remotePeerIP(r)
	if peer != nil && isTrustedProxyIP(peer) {
		return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	}
	return false
}

func isAllowedTransport(r *http.Request) bool {
	if isSecureRequest(r) {
		return true
	}
	peer := remotePeerIP(r)
	return peer != nil && peer.IsLoopback() && !isTrustedProxyIP(peer)
}

// checkCompleteOrigin enforces Finding 3: state-mutating requests must be POST and
// carry a complete Origin header matching both scheme and host:port.
func checkCompleteOrigin(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" {
		return false
	}
	orig := r.Header.Get("Origin")
	if orig == "" || orig == "null" {
		return false
	}
	u, err := url.Parse(orig)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	wantScheme := "http"
	if isSecureRequest(r) {
		wantScheme = "https"
	}
	return strings.EqualFold(u.Scheme, wantScheme) && strings.EqualFold(u.Host, r.Host)
}

func verifyRequestCSRF(r *http.Request, sess *AuthSession) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if sess == nil || len(sess.CSRFToken) != 64 {
		return false
	}
	got := r.Header.Get(csrfHeaderName)
	if len(got) != len(sess.CSRFToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRFToken)) == 1
}

func verifyPreLoginCSRF(r *http.Request) bool {
	c, err := r.Cookie(loginCSRFCookieName)
	if err != nil || len(c.Value) != 64 {
		return false
	}
	got := r.Header.Get(csrfHeaderName)
	if got == "" {
		got = r.PostForm.Get("csrf_token")
	}
	if len(got) != 64 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(got)) == 1
}

func applySecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self'; script-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
}

func isPublicLoginAsset(path string) bool {
	switch path {
	case "/webbench.css",
		"/ui/wb-csrf.js",
		"/ui/wb-theme.js",
		"/ui/webbench-ui.css",
		"/ui/webbench-ui.js",
		"/vendor-assets/talkdom.min.js",
		"/fonts/TopazPlus_a1200_v1.0.ttf",
		"/fonts/Topaz_a1200_v1.0.ttf",
		"/favicon.ico":
		return true
	}
	return false
}

func mountAuthEndpoints(mux *http.ServeMux, fsFile string) {
	mux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !isAllowedTransport(r) {
			http.Error(w, "HTTPS required for remote access", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		if err := r.ParseForm(); err != nil {
			writeBodyReadError(w, err)
			return
		}
		if !checkCompleteOrigin(r) || !verifyPreLoginCSRF(r) {
			http.Error(w, "invalid origin or CSRF token", http.StatusForbidden)
			return
		}

		username := strings.TrimSpace(r.PostForm.Get("username"))
		password := r.PostForm.Get("password")
		ip := clientIP(r)

		// Reserve rate-limit slot atomically BEFORE spawning any authentication worker
		if !reserveAuthAttempt(ip, username) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(wbui.AlertBanner("Too many login attempts. Please wait 60 seconds.").Render()))
			return
		}

		// Cap concurrent OS credential verifications to prevent PAM/PTY exhaustion
		select {
		case authVerifySem <- struct{}{}:
			defer func() { <-authVerifySem }()
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(wbui.AlertBanner("Authentication busy. Please retry.").Render()))
			return
		}

		start := time.Now()
		sysUser, err := credentialVerifier(username, password)
		if err != nil || sysUser == nil || !isAuthorizedServiceOwner(sysUser) {
			if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
				time.Sleep(250*time.Millisecond - elapsed)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(wbui.AlertBanner("Authentication failed - unauthorized or invalid credentials.").Render()))
			return
		}

		refundAuthAttemptOnSuccess(ip, username)
		sess, err := createAuthSession(sysUser)
		if err != nil {
			http.Error(w, "session error", http.StatusServiceUnavailable)
			return
		}

		setAuthenticatedUser(sysUser)
		_ = syncFilesystemMD(fsFile)
		markFingerprintCurrent()

		// Clear pre-login CSRF cookie and issue session cookie
		http.SetCookie(w, &http.Cookie{
			Name:     loginCSRFCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			Secure:   isSecureRequest(r),
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
		})
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    sess.Token,
			Path:     "/",
			HttpOnly: true,
			Secure:   isSecureRequest(r),
			SameSite: http.SameSiteStrictMode,
			MaxAge:   int(sessionMaxTTL.Seconds()),
		})
		wbui.SetTrigger(w, "login-status wb-redirect: /")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(wbui.Readout("Authenticated as "+sysUser.Username+". Loading Webbench 3.1...", true).Render()))
	})

	mux.HandleFunc("/api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sess := sessionFromRequest(r)
		if sess != nil {
			// Only closes this session's shells & cancels its streams (Fixing Finding 2 & 6)
			destroySession(sess.Token)
		}
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			Secure:   isSecureRequest(r),
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
		})
		wbui.SetTrigger(w, "status wb-redirect: /")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("Logged out"))
	})
}

func isHexToken(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func serveLoginPageWithCSRF(w http.ResponseWriter, r *http.Request, loginTemplate []byte) {
	csrf := ""
	if c, err := r.Cookie(loginCSRFCookieName); err == nil && isHexToken(c.Value) {
		csrf = c.Value
	} else {
		csrf, _ = randomHexToken(32)
		http.SetCookie(w, &http.Cookie{
			Name:     loginCSRFCookieName,
			Value:    csrf,
			Path:     "/",
			HttpOnly: true,
			Secure:   isSecureRequest(r),
			SameSite: http.SameSiteStrictMode,
			MaxAge:   3600,
		})
	}
	page := bytes.ReplaceAll(loginTemplate, []byte(csrfMetaPlaceholder), []byte(csrf))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

func serveDesktopIndexWithCSRF(w http.ResponseWriter, rawIndex []byte, sess *AuthSession) {
	page := bytes.ReplaceAll(rawIndex, []byte(csrfMetaPlaceholder), []byte(sess.CSRFToken))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

func authGateMiddleware(inner http.Handler, loginTemplate []byte, desktopIndex []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		// WBBrowser isolated proxy authenticates via per-session opaque token in URL path
		// so sandboxed iframes (without allow-same-origin) never access Webbench cookies or storage.
		if strings.HasPrefix(p, "/api/proxy/") {
			if !isAllowedTransport(r) {
				http.Error(w, "HTTPS required for remote access", http.StatusForbidden)
				return
			}
			inner.ServeHTTP(w, r)
			return
		}

		applySecurityHeaders(w)
		w.Header().Set("Cache-Control", "no-store")

		if !isAllowedTransport(r) {
			http.Error(w, "HTTPS required for remote access", http.StatusForbidden)
			return
		}
		if p == "/api/auth/login" {
			inner.ServeHTTP(w, r)
			return
		}
		if isPublicLoginAsset(p) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			inner.ServeHTTP(w, r)
			return
		}

		// Background polling (/api/mem) does not extend idle expiry so abandoned sessions expire cleanly.
		touchIdle := p != "/api/mem" && p != "/api/shell/stream" && p != "/api/chromium/stream" && p != "/api/browser/traffic"
		sess := currentSession(r, touchIdle)
		if sess == nil {
			if (p == "/" || p == "/index.html") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				serveLoginPageWithCSRF(w, r, loginTemplate)
				return
			}
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}

		// All state-mutating methods require complete Origin match + session-bound CSRF token (Finding 3).
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !checkCompleteOrigin(r) || !verifyRequestCSRF(r, sess) {
				http.Error(w, "invalid origin or CSRF token", http.StatusForbidden)
				return
			}
		}

		if p == "/" || p == "/index.html" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			serveDesktopIndexWithCSRF(w, desktopIndex, sess)
			return
		}

		ctx := context.WithValue(r.Context(), authCtxKey{}, sess)
		inner.ServeHTTP(w, r.WithContext(ctx))
	})
}

func generateSelfSignedTLS() (tls.Certificate, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	host, _ := os.Hostname()
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{Organization: []string{"Webbench 3.1"}, CommonName: orDefault(host, "localhost")},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:     []string{"localhost"},
	}
	if host != "" {
		tmpl.DNSNames = append(tmpl.DNSNames, host)
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}, nil
}
