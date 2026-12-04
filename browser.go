package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/websocket"

	"webbench/pkg/wbui"
)

const (
	browserDefaultWidth  = 920
	browserDefaultHeight = 520
	browserDefaultURL    = "about:blank"
)

type browserPaths struct {
	Root       string
	ConfigDir  string
	DataDir    string
	ProfileDir string
	CacheDir   string
	StateFile  string
}

type browserState struct {
	LastURL string `json:"lastUrl"`
}

func projectBrowserPaths(root string) browserPaths {
	base := filepath.Join(root, "browser")
	return browserPaths{
		Root:       base,
		ConfigDir:  filepath.Join(base, "config"),
		DataDir:    filepath.Join(base, "data"),
		ProfileDir: filepath.Join(base, "data", "profile"),
		CacheDir:   filepath.Join(base, "cache"),
		StateFile:  filepath.Join(base, "data", "state.json"),
	}
}

func ensureBrowserStorage(root string) (browserPaths, error) {
	p := projectBrowserPaths(root)
	for _, d := range []string{p.ConfigDir, p.DataDir, p.ProfileDir, p.CacheDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return p, err
		}
	}
	return p, nil
}

func loadBrowserState(root string) browserState {
	p, _ := ensureBrowserStorage(root)
	var st browserState
	if data, err := os.ReadFile(p.StateFile); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func saveBrowserState(root string, st browserState) {
	p, err := ensureBrowserStorage(root)
	if err != nil {
		return
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	_ = os.WriteFile(p.StateFile, append(b, '\n'), 0644)
}

func snapChromiumProfileBase() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "snap", "chromium", "common", "webbench")
}

func clearBrowserDataAndCache(root string) error {
	p := projectBrowserPaths(root)
	tmpFallback := filepath.Join(os.TempDir(), fmt.Sprintf("webbench-browser-%d", os.Geteuid()))
	targets := []string{p.ProfileDir, p.CacheDir, tmpFallback}
	if snapBase := snapChromiumProfileBase(); snapBase != "" {
		targets = append(targets, snapBase)
	}
	for _, d := range targets {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	_ = os.Remove(p.StateFile)
	_, err := ensureBrowserStorage(root)
	return err
}

type browserFrame struct {
	Frame   string `json:"frame,omitempty"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Error   string `json:"error,omitempty"`
	Running bool   `json:"running"`
}

type browserInputEvent struct {
	Kind      string  `json:"kind"` // mousePressed, mouseReleased, mouseMoved, mouseWheel, keyDown, keyUp, char
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Button    string  `json:"button"`
	ClickCnt  int     `json:"clickCount"`
	DeltaX    float64 `json:"deltaX"`
	DeltaY    float64 `json:"deltaY"`
	Key       string  `json:"key"`
	Code      string  `json:"code"`
	Text      string  `json:"text"`
	KeyCode   int     `json:"keyCode"`
	Modifiers int     `json:"modifiers"`
}

type cdpMessage struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type BrowserSession struct {
	ID         string
	OwnerToken string
	OwnerUID   string

	mu       sync.Mutex
	cmd      *exec.Cmd
	userData string
	ws       *websocket.Conn
	wsMu     sync.Mutex
	nextID   int64
	pending  map[int64]chan cdpMessage

	url     string
	title   string
	frame   string
	width   int
	height  int
	lastErr string
	running bool
	closed  bool
	subs    map[chan struct{}]struct{}
}

var (
	browserSessionsMu sync.Mutex
	browserSessions   = map[string]*BrowserSession{}
	browserLaunchMu   sync.Mutex
)

func reapProfileOwner(profileDir string) {
	lockPath := filepath.Join(profileDir, "SingletonLock")
	if target, err := os.Readlink(lockPath); err == nil {
		if idx := strings.LastIndexByte(target, '-'); idx >= 0 {
			if pid, err := strconv.Atoi(target[idx+1:]); err == nil && pid > 1 && pid != os.Getpid() {
				// Only terminate if /proc/<pid>/cmdline confirms it is using our profileDir
				if cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil && strings.Contains(string(cmdline), profileDir) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					time.Sleep(150 * time.Millisecond)
				}
			}
		}
	}
	for _, lockName := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		_ = os.Remove(filepath.Join(profileDir, lockName))
	}
}

func newChromiumBrowserApp() *wbui.App {
	return &wbui.App{
		ID:      "browser",
		Name:    "Chromium",
		Icon:    "tool",
		Width:   960,
		Height:  640,
		Comment: "Host-network Chromium browser (WebGL / Canvas)",
		Render: func(r *http.Request) wbui.Node {
			id := wbui.NextWindowID()
			initialURL := normalizeBrowserURL(r.URL.Query().Get("url"))
			if initialURL == "" {
				initialURL = normalizeBrowserURL(loadBrowserState(projectRoot).LastURL)
			}
			if initialURL == "" || initialURL == browserDefaultURL {
				initialURL = "https://example.com"
			}
			bin := findChromiumBinary()
			var warn wbui.Node
			if bin == "" {
				warn = wbui.VBox(
					wbui.AlertBanner("Chromium binary not found on host. Click 'Download Portable Chromium' to provision Chrome-for-Testing into ./browser/, or install system chromium."),
					wbui.HBox(wbui.Raw(`<button type="button" class="wb-btn" data-br-provision>Download Portable Chromium</button>`)),
					wbui.Raw(`<div class="wb-gauge" data-br-progress hidden><div class="wb-gauge-fill" data-br-progress-fill style="width:0%"></div><span class="wb-gauge-text" data-br-progress-text>0%</span></div>`),
				)
			}
			toolbar := wbui.Raw(fmt.Sprintf(
				`<div class="wb-hbox wb-browser-toolbar">`+
					`<button type="button" class="wb-btn" data-br-act="back" title="Back">&lt;</button>`+
					`<button type="button" class="wb-btn" data-br-act="forward" title="Forward">&gt;</button>`+
					`<button type="button" class="wb-btn" data-br-act="reload" title="Reload">Reload</button>`+
					`<div class="wb-string-wrap wb-grow"><input class="wb-string" data-br-url value="%s" placeholder="https://..." autocomplete="off"></div>`+
					`<button type="button" class="wb-btn" data-br-act="go">Go</button>`+
					`<button type="button" class="wb-btn" data-br-act="clear-data" title="Clear cookies, profile data, and disk cache in ./browser/">Clear Data</button>`+
					`</div>`,
				htmlEscape(initialURL),
			))
			stage := wbui.Raw(
				`<div class="wb-sysalert wb-browser-err" data-br-error hidden></div>` +
					`<div class="wb-browser-stage">` +
					`<canvas class="wb-browser-canvas" data-br-canvas tabindex="0" aria-label="Host Chromium Browser Viewport"></canvas>` +
					`</div>`,
			)
			status := wbui.Raw(
				`<div class="wb-hbox wb-browser-status">` +
					`<div class="wb-readout wb-grow" data-br-status>Starting host Chromium...</div>` +
					`<div class="wb-readout" data-br-renderer>Renderer: init</div>` +
					`</div>`,
			)
			inner := wbui.VBox(warn, toolbar, stage, status)
			return wbui.Raw(fmt.Sprintf(`<div class="wb-browser-root" id="browser-%s" data-browser="%s" data-init-url="%s">%s</div>`,
				id, id, htmlEscape(initialURL), inner.Render()))
		},
	}
}

func findChromiumBinary() string {
	if custom := strings.TrimSpace(os.Getenv("WEBBENCH_CHROMIUM_BIN")); custom != "" {
		if st, err := os.Stat(custom); err == nil && !st.IsDir() {
			return custom
		}
	}
	names := []string{
		"chromium",
		"chromium-browser",
		"google-chrome",
		"google-chrome-stable",
		"brave-browser",
		"microsoft-edge",
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil && p != "" {
			return p
		}
	}
	candidates := []string{
		"/run/current-system/sw/bin/chromium",
		"/run/current-system/sw/bin/google-chrome-stable",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/google-chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if portable := findPortableChromium(projectRoot); portable != "" {
		return portable
	}
	return ""
}

func normalizeBrowserURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || lower == "about:blank" {
		return raw
	}
	// Block dangerous local schemes like file://, javascript:, chrome://
	if strings.Contains(raw, "://") || strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "file:") {
		return "about:blank"
	}
	if strings.HasPrefix(lower, "localhost") || strings.HasPrefix(lower, "127.") || strings.HasPrefix(lower, "[::1]") {
		return "http://" + raw
	}
	return "https://" + raw
}

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func getOrStartBrowserSession(auth *AuthSession, id, initialURL string) (*BrowserSession, error) {
	if auth == nil || auth.Token == "" {
		return nil, errors.New("authentication required")
	}
	if auth.UID != strconv.Itoa(os.Geteuid()) {
		return nil, errors.New("session UID mismatch")
	}
	key := ptySessionKey(auth.Token, id)

	browserSessionsMu.Lock()
	if s, ok := browserSessions[key]; ok {
		browserSessionsMu.Unlock()
		return s, nil
	}
	// Close any other Chromium session for this owner so two processes never contend on ./browser/data/profile/
	var stale []*BrowserSession
	for k, existing := range browserSessions {
		if existing.OwnerToken == auth.Token {
			stale = append(stale, existing)
			delete(browserSessions, k)
		}
	}
	s := &BrowserSession{
		ID:         id,
		OwnerToken: auth.Token,
		OwnerUID:   auth.UID,
		pending:    make(map[int64]chan cdpMessage),
		subs:       make(map[chan struct{}]struct{}),
		width:      browserDefaultWidth,
		height:     browserDefaultHeight,
		url:        orDefault(normalizeBrowserURL(initialURL), browserDefaultURL),
	}
	browserSessions[key] = s
	browserSessionsMu.Unlock()

	for _, old := range stale {
		old.Close()
	}

	if err := s.start(); err != nil {
		s.mu.Lock()
		s.lastErr = err.Error()
		s.running = false
		s.notifyLocked()
		s.mu.Unlock()
		return s, nil
	}
	return s, nil
}

func closeBrowserSession(ownerToken, id string) {
	if ownerToken == "" {
		return
	}
	key := ptySessionKey(ownerToken, id)
	browserSessionsMu.Lock()
	s := browserSessions[key]
	if s != nil && s.OwnerToken == ownerToken {
		delete(browserSessions, key)
	} else {
		s = nil
	}
	browserSessionsMu.Unlock()
	if s != nil {
		s.Close()
	}
}

func closeBrowserSessionsForOwner(ownerToken string) {
	if ownerToken == "" {
		return
	}
	var owned []*BrowserSession
	browserSessionsMu.Lock()
	for k, s := range browserSessions {
		if s.OwnerToken == ownerToken {
			owned = append(owned, s)
			delete(browserSessions, k)
		}
	}
	browserSessionsMu.Unlock()
	for _, s := range owned {
		s.Close()
	}
}

func (s *BrowserSession) start() error {
	browserLaunchMu.Lock()
	defer browserLaunchMu.Unlock()

	bin := findChromiumBinary()
	if bin == "" {
		return errors.New("Chromium binary not found on host PATH (install chromium / google-chrome or set WEBBENCH_CHROMIUM_BIN)")
	}
	bp, err := ensureBrowserStorage(projectRoot)
	if err != nil {
		return err
	}

	err = s.launchWithProfile(bin, bp.ProfileDir, bp.CacheDir)
	if err != nil && strings.Contains(err.Error(), "exit status 21") {
		// Ubuntu Snap Chromium blocks hidden dot-dirs (~/.local/...) and isolates /tmp;
		// $HOME/snap/chromium/common/ is always writable inside Snap confinement.
		if snapBase := snapChromiumProfileBase(); snapBase != "" {
			snapProf := filepath.Join(snapBase, "profile")
			snapCache := filepath.Join(snapBase, "cache")
			_ = os.MkdirAll(snapProf, 0700)
			_ = os.MkdirAll(snapCache, 0700)
			if retryErr := s.launchWithProfile(bin, snapProf, snapCache); retryErr == nil {
				return nil
			}
		}
		tmpBase := filepath.Join(os.TempDir(), fmt.Sprintf("webbench-browser-%d", os.Geteuid()))
		tmpProfile := filepath.Join(tmpBase, "profile")
		tmpCache := filepath.Join(tmpBase, "cache")
		_ = os.MkdirAll(tmpProfile, 0700)
		_ = os.MkdirAll(tmpCache, 0700)
		if retryErr := s.launchWithProfile(bin, tmpProfile, tmpCache); retryErr == nil {
			return nil
		}
	}
	return err
}

func (s *BrowserSession) launchWithProfile(bin, profileDir, cacheDir string) error {
	port, err := pickFreeLoopbackPort()
	if err != nil {
		return err
	}
	reapProfileOwner(profileDir)

	args := []string{
		"--remote-debugging-address=127.0.0.1",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-allow-origins=*",
		"--user-data-dir=" + profileDir,
		"--disk-cache-dir=" + cacheDir,
		fmt.Sprintf("--window-size=%d,%d", s.width, s.height),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--hide-scrollbars",
		"--mute-audio",
		browserDefaultURL,
	}
	if !strings.Contains(filepath.Base(bin), "headless-shell") {
		args = append([]string{"--headless=new"}, args...)
	}
	if os.Geteuid() == 0 {
		args = append(args, "--no-sandbox", "--disable-setuid-sandbox")
	}

	var stderrBuf bytes.Buffer
	cmd := exec.Command(bin, args...)
	cmd.Stderr = &stderrBuf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to launch Chromium (%s): %w", filepath.Base(bin), err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	s.mu.Lock()
	s.cmd = cmd
	s.userData = ""
	s.mu.Unlock()

	wsURL, err := waitForCDPWebSocket(port, 12*time.Second, exited, &stderrBuf)
	if err != nil {
		s.Close()
		return err
	}
	if err := s.attachCDP(wsURL); err != nil {
		s.Close()
		return err
	}
	if s.url != "" && s.url != browserDefaultURL {
		_ = s.Navigate(s.url)
	}
	return nil
}

func formatChromiumLaunchError(baseErr error, stderr string) error {
	msg := strings.TrimSpace(stderr)
	if len(msg) > 800 {
		msg = msg[:800] + "…"
	}
	lower := strings.ToLower(msg)
	hint := ""
	switch {
	case strings.Contains(lower, "error while loading shared libraries") || strings.Contains(lower, "cannot open shared object file") || strings.Contains(lower, "no such file or directory"):
		hint = "\nFix: Host is missing Chromium runtime shared libraries.\n" +
			"• Debian/Ubuntu: apt-get update && apt-get install -y chromium\n" +
			"• NixOS: add 'chromium' to environment.systemPackages (or enable programs.nix-ld.enable = true)\n" +
			"• Fedora/RHEL: dnf install -y chromium  |  Arch: pacman -S chromium\n" +
			"Then click Reload in the Chromium window titlebar."
	case strings.Contains(lower, "sandbox") || strings.Contains(lower, "suid"):
		hint = "\nFix: Chromium sandbox failed on this host. Run Webbench as a non-root user or install system chromium."
	}
	if msg != "" {
		return fmt.Errorf("Chromium exited early (%v): %s%s", baseErr, msg, hint)
	}
	return fmt.Errorf("Chromium exited early: %v%s", baseErr, hint)
}

func waitForCDPWebSocket(port int, timeout time.Duration, exited <-chan error, stderrBuf *bytes.Buffer) (string, error) {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 800 * time.Millisecond}
	listURL := fmt.Sprintf("http://127.0.0.1:%d/json/list", port)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return "", formatChromiumLaunchError(err, stderrBuf.String())
		default:
		}
		resp, err := client.Get(listURL)
		if err == nil {
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&targets)
			_ = resp.Body.Close()
			for _, t := range targets {
				if t.Type == "page" && t.WebSocketDebuggerURL != "" {
					return t.WebSocketDebuggerURL, nil
				}
			}
		}
		time.Sleep(120 * time.Millisecond)
	}
	msg := strings.TrimSpace(stderrBuf.String())
	if len(msg) > 220 {
		msg = msg[len(msg)-220:]
	}
	if msg != "" {
		return "", fmt.Errorf("timed out waiting for Chromium DevTools: %s", msg)
	}
	return "", errors.New("timed out waiting for Chromium DevTools WebSocket")
}

func (s *BrowserSession) attachCDP(wsURL string) error {
	ws, err := websocket.Dial(wsURL, "", "http://127.0.0.1")
	if err != nil {
		return fmt.Errorf("CDP WebSocket dial failed: %w", err)
	}
	return s.attachCDPConn(ws)
}

func (s *BrowserSession) attachCDPConn(ws *websocket.Conn) error {
	s.mu.Lock()
	s.ws = ws
	s.running = true
	s.lastErr = ""
	w, h := s.width, s.height
	s.mu.Unlock()

	go s.cdpReadLoop(ws)

	_, _ = s.cdpCall("Page.enable", nil)
	_, _ = s.cdpCall("Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             w,
		"height":            h,
		"deviceScaleFactor": 1,
		"mobile":            false,
	})
	_, _ = s.cdpCall("Page.startScreencast", map[string]any{
		"format":        "jpeg",
		"quality":       80,
		"maxWidth":      w,
		"maxHeight":     h,
		"everyNthFrame": 1,
	})
	return nil
}

func (s *BrowserSession) cdpCall(method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	ws := s.ws
	closed := s.closed
	s.mu.Unlock()
	if ws == nil || closed {
		return nil, errors.New("browser session not connected")
	}
	id := atomic.AddInt64(&s.nextID, 1)
	ch := make(chan cdpMessage, 1)
	s.mu.Lock()
	s.pending[id] = ch
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()

	req := map[string]any{"id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	s.wsMu.Lock()
	err := websocket.JSON.Send(ws, req)
	s.wsMu.Unlock()
	if err != nil {
		return nil, err
	}

	select {
	case msg := <-ch:
		if msg.Error != nil {
			return nil, errors.New(msg.Error.Message)
		}
		return msg.Result, nil
	case <-time.After(10 * time.Second):
		return nil, fmt.Errorf("CDP %s timed out", method)
	}
}

func (s *BrowserSession) cdpReadLoop(ws *websocket.Conn) {
	for {
		var msg cdpMessage
		if err := websocket.JSON.Receive(ws, &msg); err != nil {
			break
		}
		if msg.ID != 0 {
			s.mu.Lock()
			ch := s.pending[msg.ID]
			s.mu.Unlock()
			if ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
			continue
		}
		switch msg.Method {
		case "Page.screencastFrame":
			var ev struct {
				Data      string `json:"data"`
				SessionID int    `json:"sessionId"`
			}
			if json.Unmarshal(msg.Params, &ev) == nil && ev.Data != "" {
				s.mu.Lock()
				s.frame = ev.Data
				s.notifyLocked()
				s.mu.Unlock()
				go func(sid int) {
					_, _ = s.cdpCall("Page.screencastFrameAck", map[string]any{"sessionId": sid})
				}(ev.SessionID)
			}
		case "Page.frameNavigated":
			var ev struct {
				Frame struct {
					ParentID string `json:"parentId"`
					URL      string `json:"url"`
				} `json:"frame"`
			}
			if json.Unmarshal(msg.Params, &ev) == nil && ev.Frame.ParentID == "" && ev.Frame.URL != "" {
				s.mu.Lock()
				s.url = ev.Frame.URL
				s.notifyLocked()
				s.mu.Unlock()
				if ev.Frame.URL != browserDefaultURL {
					saveBrowserState(projectRoot, browserState{LastURL: ev.Frame.URL})
				}
			}
		case "Page.loadEventFired":
			go s.refreshPageMeta()
		}
	}
	s.mu.Lock()
	s.running = false
	s.notifyLocked()
	s.mu.Unlock()
}

func (s *BrowserSession) refreshPageMeta() {
	res, err := s.cdpCall("Page.getNavigationHistory", nil)
	if err != nil {
		return
	}
	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"entries"`
	}
	if json.Unmarshal(res, &hist) == nil && hist.CurrentIndex >= 0 && hist.CurrentIndex < len(hist.Entries) {
		cur := hist.Entries[hist.CurrentIndex]
		s.mu.Lock()
		if cur.URL != "" {
			s.url = cur.URL
		}
		if cur.Title != "" {
			s.title = cur.Title
		}
		s.notifyLocked()
		s.mu.Unlock()
	}
}

func (s *BrowserSession) Navigate(rawURL string) error {
	target := normalizeBrowserURL(rawURL)
	if target == "" {
		return errors.New("empty URL")
	}
	_, err := s.cdpCall("Page.navigate", map[string]any{"url": target})
	if err == nil {
		s.mu.Lock()
		s.url = target
		s.notifyLocked()
		s.mu.Unlock()
	}
	return err
}

func (s *BrowserSession) NavigateHistory(delta int) error {
	res, err := s.cdpCall("Page.getNavigationHistory", nil)
	if err != nil {
		return err
	}
	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(res, &hist); err != nil {
		return err
	}
	idx := hist.CurrentIndex + delta
	if idx < 0 || idx >= len(hist.Entries) {
		return nil
	}
	_, err = s.cdpCall("Page.navigateToHistoryEntry", map[string]any{"entryId": hist.Entries[idx].ID})
	return err
}

func (s *BrowserSession) Resize(w, h int) error {
	w = clamp(w, 320, 1920)
	h = clamp(h, 200, 1200)
	s.mu.Lock()
	if s.width == w && s.height == h {
		s.mu.Unlock()
		return nil
	}
	s.width, s.height = w, h
	s.mu.Unlock()

	_, _ = s.cdpCall("Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             w,
		"height":            h,
		"deviceScaleFactor": 1,
		"mobile":            false,
	})
	_, _ = s.cdpCall("Page.stopScreencast", nil)
	_, err := s.cdpCall("Page.startScreencast", map[string]any{
		"format":        "jpeg",
		"quality":       80,
		"maxWidth":      w,
		"maxHeight":     h,
		"everyNthFrame": 1,
	})
	return err
}

func (s *BrowserSession) DispatchInput(ev browserInputEvent) error {
	switch ev.Kind {
	case "mousePressed", "mouseReleased", "mouseMoved":
		btn := ev.Button
		if btn == "" {
			btn = "left"
		}
		if ev.Kind == "mouseMoved" {
			btn = "none"
		}
		cnt := ev.ClickCnt
		if cnt <= 0 && ev.Kind != "mouseMoved" {
			cnt = 1
		}
		_, err := s.cdpCall("Input.dispatchMouseEvent", map[string]any{
			"type":       ev.Kind,
			"x":          ev.X,
			"y":          ev.Y,
			"button":     btn,
			"clickCount": cnt,
			"modifiers":  ev.Modifiers,
		})
		return err
	case "mouseWheel":
		_, err := s.cdpCall("Input.dispatchMouseEvent", map[string]any{
			"type":      "mouseWheel",
			"x":         ev.X,
			"y":         ev.Y,
			"deltaX":    ev.DeltaX,
			"deltaY":    ev.DeltaY,
			"modifiers": ev.Modifiers,
		})
		return err
	case "keyDown", "keyUp", "char":
		params := map[string]any{
			"type":                  ev.Kind,
			"key":                   ev.Key,
			"code":                  ev.Code,
			"windowsVirtualKeyCode": ev.KeyCode,
			"nativeVirtualKeyCode":  ev.KeyCode,
			"modifiers":             ev.Modifiers,
		}
		if ev.Text != "" {
			params["text"] = ev.Text
			params["unmodifiedText"] = ev.Text
		}
		_, err := s.cdpCall("Input.dispatchKeyEvent", params)
		return err
	default:
		return fmt.Errorf("unsupported input kind %q", ev.Kind)
	}
}

func (s *BrowserSession) snapshot() browserFrame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return browserFrame{
		Frame:   s.frame,
		URL:     s.url,
		Title:   s.title,
		Width:   s.width,
		Height:  s.height,
		Error:   s.lastErr,
		Running: s.running,
	}
}

func (s *BrowserSession) subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch
}

func (s *BrowserSession) unsubscribe(ch chan struct{}) {
	s.mu.Lock()
	delete(s.subs, ch)
	s.mu.Unlock()
}

func (s *BrowserSession) notifyLocked() {
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *BrowserSession) Close() {
	s.mu.Lock()
	s.closed = true
	s.running = false
	ws := s.ws
	s.ws = nil
	cmd := s.cmd
	s.cmd = nil
	userData := s.userData
	s.userData = ""
	s.mu.Unlock()

	if ws != nil {
		_ = ws.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Process.Kill()
	}
	if userData != "" {
		_ = os.RemoveAll(userData)
	}
}

func mountBrowserEndpoints(mux *http.ServeMux) {
	mux.HandleFunc("/api/browser/stream", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		id := orDefault(r.URL.Query().Get("id"), "default")
		initURL := r.URL.Query().Get("url")
		sess, err := getOrStartBrowserSession(auth, id, initURL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		send := func() error {
			if !isSessionValid(auth.Token) {
				return errors.New("session expired")
			}
			data, _ := json.Marshal(sess.snapshot())
			_, err := fmt.Fprintf(w, "data: %s\n\n", data)
			if err == nil {
				flusher.Flush()
			}
			return err
		}
		if err := send(); err != nil {
			return
		}
		ch := sess.subscribe()
		defer sess.unsubscribe(ch)

		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-auth.Done():
				return
			case <-tick.C:
				if !isSessionValid(auth.Token) {
					return
				}
			case <-ch:
				if err := send(); err != nil {
					return
				}
			}
		}
	})

	mux.HandleFunc("/api/browser/action", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		id := orDefault(r.URL.Query().Get("id"), "default")
		op := r.URL.Query().Get("op")
		if op == "close" {
			closeBrowserSession(auth.Token, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if op == "clear-data" {
			closeBrowserSessionsForOwner(auth.Token)
			if err := clearBrowserDataAndCache(projectRoot); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("Cleared Chromium profile data, cookies, and cache in ./browser/"))
			return
		}
		sess, err := getOrStartBrowserSession(auth, id, "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		switch op {
		case "nav":
			u := r.URL.Query().Get("url")
			if err := sess.Navigate(u); err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
		case "back":
			_ = sess.NavigateHistory(-1)
		case "forward":
			_ = sess.NavigateHistory(1)
		case "reload":
			_, _ = sess.cdpCall("Page.reload", nil)
		case "resize":
			bw, _ := strconv.Atoi(r.URL.Query().Get("w"))
			bh, _ := strconv.Atoi(r.URL.Query().Get("h"))
			if bw >= 320 && bh >= 200 {
				_ = sess.Resize(bw, bh)
			}
		default:
			http.Error(w, "unknown browser op", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("/api/browser/provision/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(getChromiumProvisionState())
	})

	mux.HandleFunc("/api/browser/provision", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		bin, ver, err := provisionPortableChromium(r.Context(), projectRoot, "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "Portable Chromium (%s) ready at %s", ver, bin)
	})

	mux.HandleFunc("/api/browser/input", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		id := orDefault(r.URL.Query().Get("id"), "default")
		sess, err := getOrStartBrowserSession(auth, id, "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		var ev browserInputEvent
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&ev); err != nil {
			http.Error(w, "invalid input payload", http.StatusBadRequest)
			return
		}
		_ = sess.DispatchInput(ev)
		w.WriteHeader(http.StatusNoContent)
	})
}

func browserQueryURL(base string, params url.Values) string {
	return base + "?" + params.Encode()
}
