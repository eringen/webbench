package main

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestParseCFTDownloadURL(t *testing.T) {
	manifest := `{
		"channels": {
			"Stable": {
				"version": "131.0.6778.85",
				"downloads": {
					"chrome-headless-shell": [
						{"platform": "linux64", "url": "https://storage.googleapis.com/chrome-for-testing-public/131.0.6778.85/linux64/chrome-headless-shell-linux64.zip"},
						{"platform": "mac-arm64", "url": "https://storage.googleapis.com/chrome-for-testing-public/131.0.6778.85/mac-arm64/chrome-headless-shell-mac-arm64.zip"}
					]
				}
			}
		}
	}`
	ver, dl, err := parseCFTDownloadURL([]byte(manifest), "linux64")
	if err != nil {
		t.Fatalf("parseCFTDownloadURL failed: %v", err)
	}
	if ver != "131.0.6778.85" || !strings.Contains(dl, "chrome-headless-shell-linux64.zip") {
		t.Fatalf("unexpected result: ver=%q dl=%q", ver, dl)
	}
	if _, _, err := parseCFTDownloadURL([]byte(manifest), "unknown-arch"); err == nil {
		t.Fatal("expected error for unknown platform")
	}
}

func TestExtractZipSafe(t *testing.T) {
	tmp := t.TempDir()
	goodZip := filepath.Join(tmp, "good.zip")
	f, err := os.Create(goodZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("chrome-linux64/chrome")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("elf"))
	_ = zw.Close()
	_ = f.Close()

	dest := filepath.Join(tmp, "out")
	if err := extractZipSafe(goodZip, dest, nil); err != nil {
		t.Fatalf("extractZipSafe good zip: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dest, "chrome-linux64", "chrome"))
	if err != nil || string(b) != "elf" {
		t.Fatalf("unexpected extracted content: %q err=%v", string(b), err)
	}

	// Zip-slip entry must be rejected
	badZip := filepath.Join(tmp, "bad.zip")
	bf, _ := os.Create(badZip)
	bzw := zip.NewWriter(bf)
	bw, _ := bzw.Create("../escape.txt")
	_, _ = bw.Write([]byte("nope"))
	_ = bzw.Close()
	_ = bf.Close()

	if err := extractZipSafe(badZip, dest, nil); err == nil {
		t.Fatal("expected zip-slip error")
	}
}

func TestClearChromiumDataPreservesRuntime(t *testing.T) {
	tmp := t.TempDir()
	p, err := ensureChromiumDirs(tmp)
	if err != nil {
		t.Fatal(err)
	}
	rtBin := filepath.Join(p.RuntimeDir, "chrome-headless-shell")
	_ = os.WriteFile(rtBin, []byte("bin"), 0o755)
	_ = os.WriteFile(filepath.Join(p.ProfileDir, "Cookies"), []byte("secret"), 0o600)
	_ = os.WriteFile(filepath.Join(p.CacheDir, "entry"), []byte("cached"), 0o600)
	saveChromiumState(tmp, chromiumState{LastURL: "https://nixos.org"})

	if err := clearChromiumDataAndCache(tmp); err != nil {
		t.Fatalf("clearChromiumDataAndCache: %v", err)
	}
	if _, err := os.Stat(rtBin); err != nil {
		t.Fatalf("expected runtime binary to be preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.ProfileDir, "Cookies")); !os.IsNotExist(err) {
		t.Fatal("expected profile Cookies to be removed")
	}
	if _, err := os.Stat(filepath.Join(p.CacheDir, "entry")); !os.IsNotExist(err) {
		t.Fatal("expected cache entry to be removed")
	}
}

func TestChromiumErrorHelpers(t *testing.T) {
	if !isSnapProfileError(errors.New("Chromium exited early (exit status 21): Failed to create ProcessSingleton")) {
		t.Fatal("expected Snap profile error detection")
	}
	err := formatChromiumLaunchError(errors.New("exit status 127"), "error while loading shared libraries: libatk-1.0.so.0")
	if !strings.Contains(err.Error(), "Missing Linux GUI shared libraries") {
		t.Fatalf("expected shared library hint, got: %v", err)
	}
}

type pipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}
func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9222} }

func TestCDPClientScreencastPipe(t *testing.T) {
	ln := &pipeListener{ch: make(chan net.Conn, 1), closed: make(chan struct{})}
	defer ln.Close()

	acked := make(chan int, 1)
	wsSrv := websocket.Server{
		Handler: func(ws *websocket.Conn) {
			for {
				var raw string
				if err := websocket.Message.Receive(ws, &raw); err != nil {
					return
				}
				var msg cdpMessage
				if json.Unmarshal([]byte(raw), &msg) != nil {
					continue
				}
				resp, _ := json.Marshal(map[string]any{"id": msg.ID, "result": map[string]any{}})
				_ = websocket.Message.Send(ws, string(resp))

				if msg.Method == "Page.startScreencast" {
					ev, _ := json.Marshal(map[string]any{
						"method": "Page.screencastFrame",
						"params": map[string]any{"data": "ZmFrZS1qcGVn", "sessionId": 42},
					})
					_ = websocket.Message.Send(ws, string(ev))
				}
				if msg.Method == "Page.screencastFrameAck" {
					var p struct {
						SessionID int `json:"sessionId"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					acked <- p.SessionID
				}
			}
		},
	}
	srv := &http.Server{Handler: wsSrv}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	cConn, sConn := net.Pipe()
	ln.ch <- sConn

	cfg, err := websocket.NewConfig("ws://127.0.0.1:9222/devtools/page/1", "http://127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	wsClientConn, err := websocket.NewClient(cfg, cConn)
	if err != nil {
		t.Fatalf("websocket.NewClient: %v", err)
	}
	_ = bufio.NewReader(cConn)

	client := newCDPClientFromConn(wsClientConn)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if _, err := client.Call(ctx, "Page.enable", nil); err != nil {
		t.Fatalf("Page.enable: %v", err)
	}
	if _, err := client.Call(ctx, "Page.startScreencast", map[string]any{"format": "jpeg"}); err != nil {
		t.Fatalf("Page.startScreencast: %v", err)
	}

	select {
	case ev := <-client.events:
		if ev.Method != "Page.screencastFrame" {
			t.Fatalf("unexpected event: %s", ev.Method)
		}
		var p struct {
			Data      string `json:"data"`
			SessionID int    `json:"sessionId"`
		}
		if err := json.Unmarshal(ev.Params, &p); err != nil || p.Data != "ZmFrZS1qcGVn" || p.SessionID != 42 {
			t.Fatalf("unexpected screencast params: %+v err=%v", p, err)
		}
		if _, err := client.Call(ctx, "Page.screencastFrameAck", map[string]any{"sessionId": p.SessionID}); err != nil {
			t.Fatalf("ack failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for screencastFrame event")
	}

	select {
	case sid := <-acked:
		if sid != 42 {
			t.Fatalf("expected ack sessionId 42, got %d", sid)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for server ack")
	}
}
