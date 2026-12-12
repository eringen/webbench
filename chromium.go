package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/websocket"

	"webbench/pkg/wbui"
)

type chromiumState struct {
	LastURL string `json:"lastUrl"`
}

func loadChromiumState(root string) chromiumState {
	p := resolveChromiumPaths(root)
	b, err := os.ReadFile(p.StateFile)
	if err != nil {
		return chromiumState{LastURL: "https://example.com"}
	}
	var st chromiumState
	if json.Unmarshal(b, &st) != nil || strings.TrimSpace(st.LastURL) == "" {
		st.LastURL = "https://example.com"
	}
	return st
}

func saveChromiumState(root string, st chromiumState) {
	p, err := ensureChromiumDirs(root)
	if err != nil {
		return
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(p.StateFile, b, 0o600)
}

func clearChromiumDataAndCache(root string) error {
	p := resolveChromiumPaths(root)
	for _, target := range []string{p.ProfileDir, p.StateFile, p.CacheDir} {
		if err := os.RemoveAll(target); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_, err := ensureChromiumDirs(root)
	return err
}

// ---------- Pure-Go CDP WebSocket Client ----------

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

type cdpClient struct {
	conn      *websocket.Conn
	writeMu   sync.Mutex
	nextID    int64
	pendingMu sync.Mutex
	pending   map[int64]chan cdpMessage
	events    chan cdpMessage
	done      chan struct{}
	closeOnce sync.Once
}

func dialCDP(wsURL string) (*cdpClient, error) {
	cfg, err := websocket.NewConfig(wsURL, "http://127.0.0.1")
	if err != nil {
		return nil, err
	}
	conn, err := websocket.DialConfig(cfg)
	if err != nil {
		return nil, err
	}
	return newCDPClientFromConn(conn), nil
}

func newCDPClientFromConn(conn *websocket.Conn) *cdpClient {
	conn.MaxPayloadBytes = 32 * 1024 * 1024
	c := &cdpClient{
		conn:    conn,
		pending: map[int64]chan cdpMessage{},
		events:  make(chan cdpMessage, 64),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *cdpClient) readLoop() {
	defer c.Close()
	for {
		var raw string
		if err := websocket.Message.Receive(c.conn, &raw); err != nil {
			return
		}
		var msg cdpMessage
		if json.Unmarshal([]byte(raw), &msg) != nil {
			continue
		}
		if msg.ID != 0 {
			c.pendingMu.Lock()
			ch := c.pending[msg.ID]
			delete(c.pending, msg.ID)
			c.pendingMu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}
		if msg.Method != "" {
			select {
			case c.events <- msg:
			default:
				// Drop oldest event under backpressure so screencast stays fresh
				select {
				case <-c.events:
				default:
				}
				select {
				case c.events <- msg:
				default:
				}
			}
		}
	}
}

func (c *cdpClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := atomic.AddInt64(&c.nextID, 1)
	req := map[string]any{"id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	ch := make(chan cdpMessage, 1)
	c.pendingMu.Lock()
	c.pending[id] = ch
	c.pendingMu.Unlock()

	defer func() { c.pendingMu.Lock(); delete(c.pending, id); c.pendingMu.Unlock() }()
	c.writeMu.Lock()
	deadline := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.conn.SetWriteDeadline(deadline)
	werr := websocket.Message.Send(c.conn, string(payload))
	c.writeMu.Unlock()
	if werr != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, werr
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, fmt.Errorf("CDP %s: %s (%d)", method, resp.Error.Message, resp.Error.Code)
		}
		return resp.Result, nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		return nil, errors.New("CDP connection closed")
	}
}

func (c *cdpClient) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
}

// ---------- Headless Chromium Session Management ----------

type chromiumSession struct {
	ID         string
	OwnerToken string
	OwnerUID   string
	Cmd        *exec.Cmd
	CDP        *cdpClient
	Width      int
	Height     int
	CurrentURL string
	Title      string

	mu        sync.Mutex
	closed    bool
	listeners map[chan chromiumSSEEvent]struct{}
	lastFrame string
}

type chromiumSSEEvent struct {
	Event string
	Data  string
}

var (
	chromiumMu       sync.Mutex
	chromiumSessions = map[string]*chromiumSession{}
)

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	originalLen := len(p)
	l.mu.Lock()
	defer l.mu.Unlock()
	rem := l.max - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			l.buf.Write(p[:rem])
		} else {
			l.buf.Write(p)
		}
	}
	return originalLen, nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(l.buf.String())
}

func formatChromiumLaunchError(exitErr error, stderrText string) error {
	msg := fmt.Sprintf("Chromium exited early (%v)", exitErr)
	if stderrText != "" {
		msg += ": " + stderrText
	}
	low := strings.ToLower(stderrText)
	if strings.Contains(low, "error while loading shared libraries") || strings.Contains(msg, "exit status 127") {
		msg += " — Missing Linux GUI shared libraries. Install system Chromium (e.g. `sudo apt install chromium-browser` or `sudo apt install chromium`) or install `libatk1.0-0 libatk-bridge2.0-0 libcups2 libdrm2 libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libgbm1 libasound2t64`."
	}
	return errors.New(msg)
}

func waitForCDPTarget(port int, exitCh <-chan error, stderrBuf *limitedBuffer) (string, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	listURL := fmt.Sprintf("http://127.0.0.1:%d/json/list", port)
	verURL := fmt.Sprintf("http://127.0.0.1:%d/json/version", port)
	newURL := fmt.Sprintf("http://127.0.0.1:%d/json/new?about:blank", port)

	deadline := time.Now().Add(20 * time.Second)
	triedCreate := false

	for time.Now().Before(deadline) {
		select {
		case err := <-exitCh:
			return "", formatChromiumLaunchError(err, stderrBuf.String())
		default:
		}

		resp, err := client.Get(listURL)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
			_ = resp.Body.Close()
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			if json.Unmarshal(body, &targets) == nil {
				for _, t := range targets {
					if t.Type == "page" && t.WebSocketDebuggerURL != "" {
						return t.WebSocketDebuggerURL, nil
					}
				}
			}
			// Newer headless Chromium starts with 0 page targets even after DevTools is listening.
			if !triedCreate {
				if vresp, verr := client.Get(verURL); verr == nil {
					_ = vresp.Body.Close()
					triedCreate = true
					req, _ := http.NewRequest(http.MethodPut, newURL, nil)
					if nresp, nerr := client.Do(req); nerr == nil {
						nb, _ := io.ReadAll(io.LimitReader(nresp.Body, 256*1024))
						_ = nresp.Body.Close()
						var created struct {
							WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
						}
						if json.Unmarshal(nb, &created) == nil && created.WebSocketDebuggerURL != "" {
							return created.WebSocketDebuggerURL, nil
						}
						if nresp.StatusCode == http.StatusMethodNotAllowed {
							if gresp, gerr := client.Get(newURL); gerr == nil {
								gb, _ := io.ReadAll(io.LimitReader(gresp.Body, 256*1024))
								_ = gresp.Body.Close()
								if json.Unmarshal(gb, &created) == nil && created.WebSocketDebuggerURL != "" {
									return created.WebSocketDebuggerURL, nil
								}
							}
						}
					}
				}
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if s := stderrBuf.String(); s != "" {
		return "", fmt.Errorf("timed out waiting for Chromium DevTools: %s", s)
	}
	return "", errors.New("timed out waiting for Chromium DevTools")
}

func launchChromiumAttempt(bin string, port, width, height int, profileDir, cacheDir string) (*exec.Cmd, string, error) {
	if os.Geteuid() == 0 {
		return nil, "", errors.New("Chromium requires a non-root account and its OS sandbox")
	}
	if profileDir == "" {
		return nil, "", errors.New("dedicated Chromium profile required")
	}
	if profileDir != "" {
		_ = os.MkdirAll(profileDir, 0o700)
	}
	if cacheDir != "" {
		_ = os.MkdirAll(cacheDir, 0o700)
	}

	args := []string{
		"--headless=new",
		"--remote-debugging-address=127.0.0.1",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-allow-origins=http://127.0.0.1",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
		fmt.Sprintf("--window-size=%d,%d", width, height),
	}
	if profileDir != "" {
		args = append(args, "--user-data-dir="+profileDir)
	}
	if cacheDir != "" {
		args = append(args, "--disk-cache-dir="+cacheDir)
	}
	args = append(args, "about:blank")

	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stderrBuf := &limitedBuffer{max: 800}
	cmd.Stderr = stderrBuf
	cmd.Stdout = io.Discard

	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	exitCh := make(chan error, 1)
	go func() { exitCh <- cmd.Wait() }()

	wsURL, err := waitForCDPTarget(port, exitCh, stderrBuf)
	if err != nil {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
		}
		return nil, "", err
	}
	return cmd, wsURL, nil
}

func isSnapProfileError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "exit status 21") || strings.Contains(s, "processsingleton") || strings.Contains(s, "singletonlock")
}

func launchChromiumWithFallbacks(bin string, paths chromiumPaths, width, height int) (*exec.Cmd, string, error) {
	type attempt struct {
		profile string
		cache   string
	}
	attempts := []attempt{
		{profile: paths.ProfileDir, cache: paths.CacheDir},
	}
	if runtime.GOOS == "linux" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			snapCommon := filepath.Join(home, "snap", "chromium", "common", "webbench")
			attempts = append(attempts, attempt{
				profile: filepath.Join(snapCommon, "profile"),
				cache:   filepath.Join(snapCommon, "cache"),
			})
		}
	}

	var lastErr error
	for i, att := range attempts {
		port, err := pickFreeLoopbackPort()
		if err != nil {
			return nil, "", err
		}
		cmd, wsURL, err := launchChromiumAttempt(bin, port, width, height, att.profile, att.cache)
		if err == nil {
			return cmd, wsURL, nil
		}
		lastErr = err
		if i < len(attempts)-1 && isSnapProfileError(err) {
			continue
		}
		break
	}
	return nil, "", lastErr
}

func boundedChromiumViewport(width, height int) (int, int) {
	if width < 320 {
		width = 960
	}
	if height < 240 {
		height = 560
	}
	return min(width, 2560), min(height, 1600)
}

var chromiumStartGate = make(chan struct{}, 1)
var startChromiumSession = newChromiumSession

// The persistent Chromium profile has a single owner. Concurrent windows must
// not replace one another's processes or fall back to the user's normal profile.
func getOrStartChromiumSession(auth *AuthSession, id, initialURL string, width, height int) (*chromiumSession, error) {
	if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) || id == "" || len(id) > 128 {
		return nil, errors.New("invalid Chromium session")
	}
	select {
	case <-auth.Done():
		return nil, errors.New("session expired")
	default:
	}
	select {
	case chromiumStartGate <- struct{}{}:
		defer func() { <-chromiumStartGate }()
	default:
		return nil, errors.New("Chromium is starting; retry shortly")
	}
	chromiumMu.Lock()
	existing := chromiumSessions[id]
	count := len(chromiumSessions)
	chromiumMu.Unlock()
	if existing != nil {
		if existing.OwnerToken != auth.Token {
			return nil, errors.New("forbidden Chromium ownership")
		}
		return existing, nil
	}
	if count > 0 {
		return nil, errors.New("close the existing Chromium window before opening another")
	}
	sess, err := startChromiumSession(id, auth.Token, auth.UID, initialURL, width, height)
	if err != nil {
		return nil, err
	}
	chromiumMu.Lock()
	select {
	case <-auth.Done():
		chromiumMu.Unlock()
		sess.Close()
		return nil, errors.New("session expired")
	default:
		chromiumSessions[id] = sess
	}
	chromiumMu.Unlock()
	return sess, nil
}

func newChromiumSession(id, ownerToken, ownerUID, initialURL string, width, height int) (*chromiumSession, error) {
	if width < 320 {
		width = 960
	}
	if height < 240 {
		height = 560
	}
	width, height = boundedChromiumViewport(width, height)
	bin := findChromiumBinary(projectRoot)
	if bin == "" {
		return nil, errors.New("no Chromium binary found; click 'Provision Chromium' or install system chromium")
	}
	paths, err := ensureChromiumDirs(projectRoot)
	if err != nil {
		return nil, err
	}

	cmd, wsURL, err := launchChromiumWithFallbacks(bin, paths, width, height)
	if err != nil {
		return nil, err
	}

	cdp, err := dialCDP(wsURL)
	if err != nil {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil, fmt.Errorf("CDP WebSocket dial failed: %w", err)
	}

	s := &chromiumSession{
		ID:         id,
		OwnerToken: ownerToken,
		OwnerUID:   ownerUID,
		Cmd:        cmd,
		CDP:        cdp,
		Width:      width,
		Height:     height,
		CurrentURL: initialURL,
		listeners:  map[chan chromiumSSEEvent]struct{}{},
	}

	if err := s.initCDP(initialURL); err != nil {
		s.Close()
		return nil, err
	}
	go s.eventLoop()
	return s, nil
}

func (s *chromiumSession) initCDP(initialURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := s.CDP.Call(ctx, "Page.enable", nil); err != nil {
		return err
	}
	_, _ = s.CDP.Call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             s.Width,
		"height":            s.Height,
		"deviceScaleFactor": 1,
		"mobile":            false,
	})
	if _, err := s.CDP.Call(ctx, "Page.startScreencast", map[string]any{
		"format":        "jpeg",
		"quality":       72,
		"maxWidth":      s.Width,
		"maxHeight":     s.Height,
		"everyNthFrame": 1,
	}); err != nil {
		return err
	}
	if initialURL != "" {
		_, _ = s.CDP.Call(ctx, "Page.navigate", map[string]any{"url": initialURL})
	}
	return nil
}

func (s *chromiumSession) broadcast(ev chromiumSSEEvent) {
	s.mu.Lock()
	if ev.Event == "frame" {
		s.lastFrame = ev.Data
	}
	for ch := range s.listeners {
		select {
		case ch <- ev:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
	s.mu.Unlock()
}

func (s *chromiumSession) eventLoop() {
	for {
		select {
		case <-s.CDP.done:
			s.broadcast(chromiumSSEEvent{Event: "status", Data: "Chromium disconnected"})
			return
		case msg := <-s.CDP.events:
			switch msg.Method {
			case "Page.screencastFrame":
				var p struct {
					Data      string `json:"data"`
					SessionID int    `json:"sessionId"`
				}
				if json.Unmarshal(msg.Params, &p) == nil && p.Data != "" {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					_, _ = s.CDP.Call(ctx, "Page.screencastFrameAck", map[string]any{"sessionId": p.SessionID})
					cancel()
					s.broadcast(chromiumSSEEvent{Event: "frame", Data: p.Data})
				}
			case "Page.frameNavigated":
				var p struct {
					Frame struct {
						ParentID string `json:"parentId"`
						URL      string `json:"url"`
					} `json:"frame"`
				}
				if json.Unmarshal(msg.Params, &p) == nil && p.Frame.ParentID == "" && p.Frame.URL != "" {
					s.mu.Lock()
					s.CurrentURL = p.Frame.URL
					s.mu.Unlock()
					if strings.HasPrefix(p.Frame.URL, "http://") || strings.HasPrefix(p.Frame.URL, "https://") {
						saveChromiumState(projectRoot, chromiumState{LastURL: p.Frame.URL})
					}
					meta, _ := json.Marshal(map[string]string{"url": p.Frame.URL})
					s.broadcast(chromiumSSEEvent{Event: "meta", Data: string(meta)})
				}
			}
		}
	}
}

func (s *chromiumSession) subscribe() (chan chromiumSSEEvent, string) {
	ch := make(chan chromiumSSEEvent, 16)
	s.mu.Lock()
	s.listeners[ch] = struct{}{}
	last := s.lastFrame
	s.mu.Unlock()
	return ch, last
}

func (s *chromiumSession) unsubscribe(ch chan chromiumSSEEvent) {
	s.mu.Lock()
	delete(s.listeners, ch)
	s.mu.Unlock()
}

func (s *chromiumSession) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()

	if s.CDP != nil {
		s.CDP.Close()
	}
	if s.Cmd != nil && s.Cmd.Process != nil {
		_ = syscall.Kill(-s.Cmd.Process.Pid, syscall.SIGTERM)
		_ = s.Cmd.Process.Kill()
	}
}

func getChromiumSession(id string) *chromiumSession {
	chromiumMu.Lock()
	defer chromiumMu.Unlock()
	return chromiumSessions[id]
}

func closeChromiumSession(id string) {
	chromiumMu.Lock()
	s := chromiumSessions[id]
	delete(chromiumSessions, id)
	chromiumMu.Unlock()
	if s != nil {
		s.Close()
	}
}

func closeChromiumSessionsForOwner(ownerToken string) {
	if ownerToken == "" {
		return
	}
	var toClose []*chromiumSession
	chromiumMu.Lock()
	for id, s := range chromiumSessions {
		if s.OwnerToken == ownerToken {
			toClose = append(toClose, s)
			delete(chromiumSessions, id)
		}
	}
	chromiumMu.Unlock()
	for _, s := range toClose {
		s.Close()
	}
}

// ---------- Chromium App (Headless Host Chromium via CDP + WebGL/Canvas) ----------

func newChromiumApp() *wbui.App {
	return &wbui.App{
		ID:      "chromium",
		Name:    "Chromium",
		Icon:    "tool",
		Width:   980,
		Height:  640,
		Comment: "Headless Host Chromium (CDP + WebGL/2D Canvas)",
		Render: func(r *http.Request) wbui.Node {
			id := wbui.NextWindowID()
			st := loadChromiumState(projectRoot)
			initialURL := normalizeBrowserURL(r.URL.Query().Get("url"))
			if initialURL == "" {
				initialURL = normalizeBrowserURL(st.LastURL)
			}
			if initialURL == "" {
				initialURL = "https://example.com"
			}
			bin := findChromiumBinary(projectRoot)
			hasBin := "0"
			statusText := "No Chromium binary detected — click 'Provision Chromium' or install system chromium."
			if bin != "" {
				hasBin = "1"
				statusText = "Starting headless Chromium (" + filepath.Base(bin) + ")..."
			}

			toolbar := wbui.Raw(fmt.Sprintf(
				`<div class="wb-hbox wb-browser-toolbar">`+
					`<button type="button" class="wb-btn" data-chr-act="back" title="Back">&lt;</button>`+
					`<button type="button" class="wb-btn" data-chr-act="forward" title="Forward">&gt;</button>`+
					`<button type="button" class="wb-btn" data-chr-act="reload" title="Reload">Reload</button>`+
					`<div class="wb-string-wrap wb-grow"><input class="wb-string" data-chr-url value="%s" placeholder="https://..." autocomplete="off"></div>`+
					`<button type="button" class="wb-btn" data-chr-act="go">Go</button>`+
					`<button type="button" class="wb-btn" data-chr-act="provision" title="Download portable Chrome for Testing">Provision</button>`+
					`<button type="button" class="wb-btn" data-chr-act="clear-data" title="Wipe ./chromium/data and ./chromium/cache">Clear Data</button>`+
					`</div>`,
				html.EscapeString(initialURL),
			))

			provBox := wbui.Raw(
				`<div class="wb-vbox" data-chr-prov hidden>` +
					`<div class="wb-gauge"><div class="wb-gauge-fill" data-chr-prov-fill style="width:0%"></div><span class="wb-gauge-label" data-chr-prov-label>Ready</span></div>` +
					`</div>`,
			)

			errBox := wbui.Raw(`<div class="wb-sysalert wb-browser-err" data-chr-error hidden></div>`)

			stage := wbui.Raw(
				`<div class="wb-browser-stage" data-chr-stage>` +
					`<canvas class="wb-browser-canvas" data-chr-canvas tabindex="0" width="960" height="520"></canvas>` +
					`</div>`,
			)

			statusBar := wbui.Raw(fmt.Sprintf(
				`<div class="wb-hbox wb-browser-status">`+
					`<div class="wb-readout wb-grow" data-chr-status>%s</div>`+
					`<div class="wb-readout" data-chr-renderer>CDP</div>`+
					`</div>`,
				html.EscapeString(statusText),
			))

			return wbui.Raw(fmt.Sprintf(
				`<div class="wb-browser-root" id="chromium-%s" data-chromium="%s" data-init-url="%s" data-has-bin="%s">%s</div>`,
				html.EscapeString(id), html.EscapeString(id), html.EscapeString(initialURL), hasBin,
				wbui.VBox(toolbar, provBox, errBox, stage, statusBar).Render(),
			))
		},
	}
}

// ---------- Chromium HTTP Endpoints ----------

func mountChromiumEndpoints(mux *http.ServeMux) {
	mux.HandleFunc("/api/chromium/stream", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			http.Error(w, "missing id", http.StatusBadRequest)
			return
		}
		width, _ := strconv.Atoi(r.URL.Query().Get("w"))
		height, _ := strconv.Atoi(r.URL.Query().Get("h"))
		initURL := normalizeBrowserURL(r.URL.Query().Get("url"))
		if initURL == "" {
			initURL = loadChromiumState(projectRoot).LastURL
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Connection", "keep-alive")

		sendSSE := func(ev, data string) error {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
			_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, strings.ReplaceAll(data, "\n", " "))
			if err == nil {
				flusher.Flush()
			}
			return err
		}

		sess, err := getOrStartChromiumSession(auth, id, initURL, width, height)
		if err != nil {
			sendSSE("error", err.Error())
			return
		}

		ch, lastFrame := sess.subscribe()
		defer sess.unsubscribe(ch)

		if err := sendSSE("status", "Connected to headless Chromium"); err != nil {
			return
		}
		if lastFrame != "" {
			if err := sendSSE("frame", lastFrame); err != nil {
				return
			}
		}

		keepalive := time.NewTicker(20 * time.Second)
		defer keepalive.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-auth.Done():
				return
			case <-sess.CDP.done:
				return
			case <-keepalive.C:
				if !isSessionValid(auth.Token) {
					return
				}
				if err := sendSSE("ping", ""); err != nil {
					return
				}
			case ev := <-ch:
				if err := sendSSE(ev.Event, ev.Data); err != nil {
					return
				}
			}
		}
	})

	mux.HandleFunc("/api/chromium/input", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		sess := getChromiumSession(id)
		if sess == nil || sess.OwnerToken != auth.Token {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}

		var ev struct {
			Kind      string  `json:"kind"`
			Type      string  `json:"type"`
			X         float64 `json:"x"`
			Y         float64 `json:"y"`
			Button    string  `json:"button"`
			Buttons   int     `json:"buttons"`
			Clicks    int     `json:"clicks"`
			DeltaX    float64 `json:"deltaX"`
			DeltaY    float64 `json:"deltaY"`
			Key       string  `json:"key"`
			Code      string  `json:"code"`
			Text      string  `json:"text"`
			Modifiers int     `json:"modifiers"`
			Width     int     `json:"width"`
			Height    int     `json:"height"`
		}
		if !decodeRequestJSON(w, r, 16*1024, &ev) {
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		switch ev.Kind {
		case "mouse":
			params := map[string]any{
				"type":       ev.Type,
				"x":          ev.X,
				"y":          ev.Y,
				"modifiers":  ev.Modifiers,
				"clickCount": ev.Clicks,
			}
			if ev.Button != "" {
				params["button"] = ev.Button
			}
			if ev.Buttons != 0 {
				params["buttons"] = ev.Buttons
			}
			if ev.Type == "mouseWheel" {
				params["deltaX"] = ev.DeltaX
				params["deltaY"] = ev.DeltaY
			}
			_, _ = sess.CDP.Call(ctx, "Input.dispatchMouseEvent", params)
		case "key":
			params := map[string]any{
				"type":      ev.Type,
				"key":       ev.Key,
				"code":      ev.Code,
				"modifiers": ev.Modifiers,
			}
			if ev.Text != "" {
				params["text"] = ev.Text
				params["unmodifiedText"] = ev.Text
			}
			_, _ = sess.CDP.Call(ctx, "Input.dispatchKeyEvent", params)
		case "resize":
			ev.Width, ev.Height = boundedChromiumViewport(ev.Width, ev.Height)
			if ev.Width >= 320 && ev.Height >= 240 {
				sess.mu.Lock()
				sess.Width = ev.Width
				sess.Height = ev.Height
				sess.mu.Unlock()
				_, _ = sess.CDP.Call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
					"width":             ev.Width,
					"height":            ev.Height,
					"deviceScaleFactor": 1,
					"mobile":            false,
				})
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("/api/chromium/action", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		op := strings.TrimSpace(r.URL.Query().Get("op"))

		if op == "clear-data" {
			select {
			case chromiumStartGate <- struct{}{}:
				defer func() { <-chromiumStartGate }()
			default:
				http.Error(w, "Chromium busy", http.StatusConflict)
				return
			}
			chromiumMu.Lock()
			foreign := false
			for _, s := range chromiumSessions {
				if s.OwnerToken != auth.Token {
					foreign = true
				}
			}
			chromiumMu.Unlock()
			if foreign {
				http.Error(w, "Chromium profile is in use by another session", http.StatusConflict)
				return
			}
			closeChromiumSessionsForOwner(auth.Token)
			if err := clearChromiumDataAndCache(projectRoot); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("Cleared ./chromium/data and ./chromium/cache"))
			return
		}
		if op == "close" {
			if s := getChromiumSession(id); s != nil && s.OwnerToken == auth.Token {
				closeChromiumSession(id)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		sess := getChromiumSession(id)
		if sess == nil || sess.OwnerToken != auth.Token {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		switch op {
		case "navigate":
			target := normalizeBrowserURL(r.URL.Query().Get("url"))
			if target == "" {
				http.Error(w, "invalid url", http.StatusBadRequest)
				return
			}
			if _, err := sess.CDP.Call(ctx, "Page.navigate", map[string]any{"url": target}); err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
		case "reload":
			_, _ = sess.CDP.Call(ctx, "Page.reload", map[string]any{"ignoreCache": false})
		case "back", "forward":
			raw, err := sess.CDP.Call(ctx, "Page.getNavigationHistory", nil)
			if err == nil {
				var hist struct {
					CurrentIndex int `json:"currentIndex"`
					Entries      []struct {
						ID int `json:"id"`
					} `json:"entries"`
				}
				if json.Unmarshal(raw, &hist) == nil {
					nextIdx := hist.CurrentIndex - 1
					if op == "forward" {
						nextIdx = hist.CurrentIndex + 1
					}
					if nextIdx >= 0 && nextIdx < len(hist.Entries) {
						_, _ = sess.CDP.Call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": hist.Entries[nextIdx].ID})
					}
				}
			}
		default:
			http.Error(w, "unknown op", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("/api/chromium/provision", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		st := startChromiumProvisionAsync(projectRoot)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})

	mux.HandleFunc("/api/chromium/provision/status", func(w http.ResponseWriter, r *http.Request) {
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
}
