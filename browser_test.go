package main

import (
	"archive/zip"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

type pipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn, 1), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error { l.once.Do(func() { close(l.closed) }); return nil }
func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0} }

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
		{"file:///etc/passwd", "about:blank"},
		{"javascript:alert(1)", "about:blank"},
		{"data:text/html,hi", "about:blank"},
	}
	for _, tc := range cases {
		if got := normalizeBrowserURL(tc.in); got != tc.want {
			t.Errorf("normalizeBrowserURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBrowserFindChromiumOverride(t *testing.T) {
	fakeBin := filepath.Join(t.TempDir(), "chromium")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WEBBENCH_CHROMIUM_BIN", fakeBin)
	if got := findChromiumBinary(); got != fakeBin {
		t.Fatalf("findChromiumBinary() = %q, want %q", got, fakeBin)
	}
}

func TestBrowserCDPEngineScreencastAndInput(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	ackReceived := make(chan struct{}, 1)

	ln := newPipeListener()
	srv := &http.Server{Handler: websocket.Handler(func(ws *websocket.Conn) {
		for {
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := websocket.JSON.Receive(ws, &req); err != nil {
				return
			}
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()

			_ = websocket.JSON.Send(ws, map[string]any{"id": req.ID, "result": map[string]any{}})

			if req.Method == "Page.startScreencast" {
				_ = websocket.JSON.Send(ws, map[string]any{
					"method": "Page.screencastFrame",
					"params": map[string]any{
						"data":      "ZmFrZWpwZWc=",
						"sessionId": 42,
					},
				})
			}
			if req.Method == "Page.screencastFrameAck" {
				select {
				case ackReceived <- struct{}{}:
				default:
				}
			}
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close(); _ = ln.Close() }()

	clientConn, serverConn := net.Pipe()
	ln.ch <- serverConn
	cfg, err := websocket.NewConfig("ws://127.0.0.1/devtools/page/1", "http://127.0.0.1/")
	if err != nil {
		t.Fatal(err)
	}
	wsConn, err := websocket.NewClient(cfg, clientConn)
	if err != nil {
		t.Fatalf("websocket.NewClient failed: %v", err)
	}

	sess := &BrowserSession{
		ID:      "test-cdp",
		pending: make(map[int64]chan cdpMessage),
		subs:    make(map[chan struct{}]struct{}),
		width:   800,
		height:  500,
	}
	defer sess.Close()

	if err := sess.attachCDPConn(wsConn); err != nil {
		t.Fatalf("attachCDPConn failed: %v", err)
	}

	select {
	case <-ackReceived:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Page.screencastFrameAck")
	}

	snap := sess.snapshot()
	if snap.Frame != "ZmFrZWpwZWc=" || !snap.Running {
		t.Fatalf("unexpected browser snapshot: %+v", snap)
	}

	if err := sess.Navigate("example.com"); err != nil {
		t.Fatalf("Navigate failed: %v", err)
	}
	if err := sess.DispatchInput(browserInputEvent{Kind: "mousePressed", X: 100, Y: 50, Button: "left"}); err != nil {
		t.Fatalf("DispatchInput mousePressed failed: %v", err)
	}
	if err := sess.DispatchInput(browserInputEvent{Kind: "keyDown", Key: "a", Text: "a"}); err != nil {
		t.Fatalf("DispatchInput keyDown failed: %v", err)
	}

	mu.Lock()
	joined := strings.Join(methods, ",")
	mu.Unlock()
	for _, want := range []string{"Page.enable", "Emulation.setDeviceMetricsOverride", "Page.startScreencast", "Page.screencastFrameAck", "Page.navigate", "Input.dispatchMouseEvent", "Input.dispatchKeyEvent"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing CDP call %q in %q", want, joined)
		}
	}
}

func TestBrowserAppRenderAndAuthGate(t *testing.T) {
	tmpDir := t.TempDir()
	fsPath := filepath.Join(tmpDir, "filesystem.md")
	cwd, _ := mustGetwd(), ""
	handler := withTestAuth(t, newHandler(fsPath, cwd))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/apps/browser", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/apps/browser status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"data-browser", "data-br-canvas", "data-br-url", "data-br-renderer"} {
		if !strings.Contains(body, want) {
			t.Errorf("browser app HTML missing %q", want)
		}
	}

	// Unauthenticated POST to /api/browser/input must be blocked by auth gate
	rawHandler := newHandler(fsPath, cwd)
	reqUnauth := httptest.NewRequest(http.MethodPost, "/api/browser/input?id=x", strings.NewReader(`{"kind":"mousePressed"}`))
	recUnauth := httptest.NewRecorder()
	rawHandler.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized && recUnauth.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 for unauthenticated /api/browser/input, got %d", recUnauth.Code)
	}

	// Valid JSON check
	b, _ := json.Marshal(browserFrame{URL: "https://example.com", Running: true})
	if !strings.Contains(string(b), `"running":true`) {
		t.Fatalf("unexpected frame JSON: %s", b)
	}
}

func TestChromiumProvisionManifestAndExtract(t *testing.T) {
	sampleManifest := []byte(`{
		"channels": {
			"Stable": {
				"version": "131.0.6778.85",
				"downloads": {
					"chrome-headless-shell": [
						{"platform": "linux64", "url": "https://storage.googleapis.com/cft/linux64.zip"},
						{"platform": "mac-arm64", "url": "https://storage.googleapis.com/cft/mac-arm64.zip"},
						{"platform": "mac-x64", "url": "https://storage.googleapis.com/cft/mac-x64.zip"}
					]
				}
			}
		}
	}`)
	ver, dl, err := resolveCFTDownloadURL(sampleManifest, "darwin", "arm64")
	if err != nil || ver != "131.0.6778.85" || !strings.HasSuffix(dl, "mac-arm64.zip") {
		t.Fatalf("resolveCFTDownloadURL(darwin/arm64) = %q, %q, %v", ver, dl, err)
	}
	if _, _, err := resolveCFTDownloadURL(sampleManifest, "linux", "arm64"); err == nil {
		t.Fatal("expected unsupported platform error for linux/arm64")
	}

	// Build a sample zip containing chrome-headless-shell and verify safe extraction + discovery
	root := t.TempDir()
	zipPath := filepath.Join(root, "cft.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, err := zw.Create("chrome-headless-shell-test/chrome-headless-shell")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("#!/bin/sh\necho ok\n"))
	_ = zw.Close()
	_ = zf.Close()

	dest := portableChromiumDir(root)
	if err := extractChromiumZip(zipPath, dest); err != nil {
		t.Fatalf("extractChromiumZip failed: %v", err)
	}
	bin := findPortableChromium(root)
	if bin == "" || filepath.Base(bin) != "chrome-headless-shell" {
		t.Fatalf("findPortableChromium() = %q, expected chrome-headless-shell", bin)
	}
	if info, err := os.Stat(bin); err != nil || info.Mode()&0111 == 0 {
		t.Fatalf("expected executable permissions on %s: %v", bin, err)
	}
}

func TestBrowserStructuredStorageAndClearData(t *testing.T) {
	origRoot := projectRoot
	tmpRoot := t.TempDir()
	projectRoot = tmpRoot
	t.Cleanup(func() { projectRoot = origRoot })

	bp, err := ensureBrowserStorage(tmpRoot)
	if err != nil {
		t.Fatal(err)
	}
	saveBrowserState(tmpRoot, browserState{LastURL: "https://nixos.org"})
	if err := os.WriteFile(filepath.Join(bp.ProfileDir, "Cookies"), []byte("cookie-data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bp.CacheDir, "entry.bin"), []byte("cache-data"), 0600); err != nil {
		t.Fatal(err)
	}
	// Put a marker in browser/runtime/ to ensure clear-data preserves downloaded portable Chromium!
	rtMarker := filepath.Join(bp.Root, "runtime", "keep-me")
	if err := os.MkdirAll(filepath.Dir(rtMarker), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rtMarker, []byte("runtime"), 0644); err != nil {
		t.Fatal(err)
	}

	if got := loadBrowserState(tmpRoot).LastURL; got != "https://nixos.org" {
		t.Fatalf("loadBrowserState().LastURL = %q", got)
	}

	fsPath := filepath.Join(tmpRoot, "filesystem.md")
	handler := withTestAuth(t, newHandler(fsPath, ""))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/browser/action?id=test&op=clear-data", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("clear-data failed: %d %s", rec.Code, rec.Body.String())
	}
	if fileExists(filepath.Join(bp.ProfileDir, "Cookies")) || fileExists(filepath.Join(bp.CacheDir, "entry.bin")) || fileExists(bp.StateFile) {
		t.Fatal("expected profile cookies, cache, and state.json to be cleared")
	}
	if !fileExists(rtMarker) {
		t.Fatal("clear-data must preserve ./browser/runtime/")
	}
}
