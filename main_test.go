package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func withTestAuth(t *testing.T, h http.Handler) http.Handler {
	t.Helper()
	u, err := user.Current()
	if err != nil || u == nil {
		u = &user.User{Username: "testuser", Uid: "1000", HomeDir: t.TempDir()}
	}
	sess, err := createAuthSession(u)
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.Token})
		h.ServeHTTP(w, r)
	})
}

func TestWebbenchBackendFeatures(t *testing.T) {
	tmpDir := t.TempDir()
	fsPath := filepath.Join(tmpDir, "filesystem.md")
	workArea := filepath.Join(tmpDir, "sandbox")
	if err := os.MkdirAll(workArea, 0755); err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	handler := withTestAuth(t, newHandler(fsPath, cwd))

	// 1. Test /api/rescan writes filesystem.md AND returns rendered wbui desktop icons
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/rescan", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `class="wb-icon"`) {
		t.Fatalf("/api/rescan status = %d, body = %s", rec.Code, rec.Body.String())
	}
	mdBytes, err := os.ReadFile(fsPath)
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdBytes)
	if !strings.Contains(md, "## Drive: ") {
		t.Fatalf("expected system drives in filesystem.md")
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		if !strings.Contains(md, "## Drawer: "+u.Username) {
			t.Fatalf("expected user drawer %q in filesystem.md", u.Username)
		}
	}

	// 1b. Test /api/desktop, /api/open, /api/win rendered via pkg/wbui
	recDesk := httptest.NewRecorder()
	handler.ServeHTTP(recDesk, httptest.NewRequest(http.MethodGet, "/api/desktop", nil))
	if recDesk.Code != http.StatusOK || !strings.Contains(recDesk.Body.String(), "Apps") {
		t.Fatalf("/api/desktop failed: %d", recDesk.Code)
	}
	recAbout := httptest.NewRecorder()
	handler.ServeHTTP(recAbout, httptest.NewRequest(http.MethodGet, "/api/win?kind=about", nil))
	if recAbout.Code != http.StatusOK || !strings.Contains(recAbout.Body.String(), "About Webbench") {
		t.Fatalf("/api/win?kind=about failed: %d", recAbout.Code)
	}
	recOpenApps := httptest.NewRecorder()
	handler.ServeHTTP(recOpenApps, httptest.NewRequest(http.MethodGet, "/api/open?path=Apps", nil))
	if recOpenApps.Code != http.StatusOK || !strings.Contains(recOpenApps.Body.String(), "GadTools Gallery") {
		t.Fatalf("/api/open?path=Apps failed: %d %s", recOpenApps.Code, recOpenApps.Body.String())
	}

	// 2. Test /api/mem returns live memory readout for top Webbench bar
	recMem := httptest.NewRecorder()
	handler.ServeHTTP(recMem, httptest.NewRequest(http.MethodGet, "/api/mem", nil))
	if recMem.Code != http.StatusOK {
		t.Fatalf("/api/mem status = %d", recMem.Code)
	}
	memText := recMem.Body.String()
	if !strings.Contains(memText, "free mem") || !strings.Contains(memText, "in use") {
		t.Fatalf("unexpected /api/mem output: %q", memText)
	}
	t.Logf("Top bar memory output: %s", memText)

	// 3. Test real file manipulations (/api/fs/op: mkdir, touch, write, copy, rename, delete)
	doOp := func(q string, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/fs/op?"+q, bytes.NewBufferString(body))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("fs/op %s failed: %d %s", q, w.Code, w.Body.String())
		}
		if w.Header().Get("X-TalkDOM-Trigger") == "" {
			t.Fatalf("expected X-TalkDOM-Trigger header on fs/op %s", q)
		}
		return w
	}

	doOp("op=mkdir&path="+url.QueryEscape(workArea)+"&name=Docs", "")
	docsDir := filepath.Join(workArea, "Docs")
	if st, err := os.Stat(docsDir); err != nil || !st.IsDir() {
		t.Fatalf("mkdir Docs not reflected on disk")
	}

	doOp("op=touch&path="+url.QueryEscape(docsDir)+"&name=note.txt", "")
	noteFile := filepath.Join(docsDir, "note.txt")
	doOp("op=write&path="+url.QueryEscape(noteFile), "hello webbench\n")
	if b, err := os.ReadFile(noteFile); err != nil || string(b) != "hello webbench\n" {
		t.Fatalf("write note.txt failed: %v %q", err, string(b))
	}

	doOp("op=copy&path="+url.QueryEscape(noteFile), "")
	copyFile := filepath.Join(docsDir, "Copy_of_note.txt")
	if !fileExists(copyFile) {
		t.Fatalf("expected Copy_of_note.txt to exist")
	}

	doOp("op=rename&path="+url.QueryEscape(copyFile)+"&name=backup.txt", "")
	backupFile := filepath.Join(docsDir, "backup.txt")
	if !fileExists(backupFile) || fileExists(copyFile) {
		t.Fatalf("rename to backup.txt failed")
	}

	doOp("op=delete&path="+url.QueryEscape(backupFile), "")
	if fileExists(backupFile) {
		t.Fatalf("delete backup.txt failed")
	}

	// 4. Test external file manipulation detection via watched dir + /api/mem X-TalkDOM-Trigger
	watchDir(docsDir)
	markFingerprintCurrent()
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(docsDir, "external.txt"), []byte("from outside"), 0644); err != nil {
		t.Fatal(err)
	}
	recMem2 := httptest.NewRecorder()
	handler.ServeHTTP(recMem2, httptest.NewRequest(http.MethodGet, "/api/mem", nil))
	if !strings.Contains(recMem2.Header().Get("X-TalkDOM-Trigger"), "windows refresh: all") {
		t.Fatalf("expected /api/mem to emit X-TalkDOM-Trigger after external file creation, got %q", recMem2.Header().Get("X-TalkDOM-Trigger"))
	}

	// 5. Test CLI reflecting real host shell (cd + file creation + pwd persistence)
	setShellCwd("testsh", workArea)
	reqSh1 := httptest.NewRequest(http.MethodPost, "/api/shell?id=testsh&cmd="+url.QueryEscape("cd Docs && printf 'shell-ok' > from_shell.txt && pwd"), nil)
	recSh1 := httptest.NewRecorder()
	handler.ServeHTTP(recSh1, reqSh1)
	if recSh1.Code != http.StatusOK {
		t.Fatalf("/api/shell failed: %d %s", recSh1.Code, recSh1.Body.String())
	}
	if !fileExists(filepath.Join(docsDir, "from_shell.txt")) {
		t.Fatalf("shell file creation not reflected on disk")
	}
	if getShellCwd("testsh") != docsDir {
		// Handle macOS /var -> /private/var symlink resolution in pwd
		realDocs, _ := filepath.EvalSymlinks(docsDir)
		realGot, _ := filepath.EvalSymlinks(getShellCwd("testsh"))
		if realGot != realDocs {
			t.Fatalf("expected shell cwd %q, got %q", realDocs, realGot)
		}
	}
	if !strings.Contains(recSh1.Header().Get("X-TalkDOM-Trigger"), "prompt-testsh prompt:") {
		t.Fatalf("expected prompt update in X-TalkDOM-Trigger, got %q", recSh1.Header().Get("X-TalkDOM-Trigger"))
	}

	// 6. Test Webbench UI SDK built-in apps (/api/apps/sysmon & /api/apps/gadtools)
	if !strings.Contains(md, "## Drawer: Apps") || !strings.Contains(md, "### File: GadTools Gallery") {
		t.Fatalf("expected SDK Apps drawer in filesystem.md")
	}
	recApp := httptest.NewRecorder()
	handler.ServeHTTP(recApp, httptest.NewRequest(http.MethodGet, "/api/apps/sysmon", nil))
	if recApp.Code != http.StatusOK || !strings.Contains(recApp.Body.String(), "sysmon-tabs") {
		t.Fatalf("GET /api/apps/sysmon failed: %d", recApp.Code)
	}
	recGT := httptest.NewRecorder()
	reqGT := httptest.NewRequest(http.MethodPost, "/api/apps/gadtools/submit", strings.NewReader("profile=NixBox&screen_mode=PAL&repeat_speed=80&show_dotfiles=false&boot_target=graphical"))
	reqGT.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handler.ServeHTTP(recGT, reqGT)
	if recGT.Code != http.StatusOK || !strings.Contains(recGT.Body.String(), "NixBox") || !strings.Contains(recGT.Body.String(), "Mode=PAL") {
		t.Fatalf("POST /api/apps/gadtools/submit failed: %d %s", recGT.Code, recGT.Body.String())
	}
}

func TestInteractivePTYShell(t *testing.T) {
	fe := projectFishPaths(projectRoot)
	origHist, hadHist := []byte(nil), false
	if b, err := os.ReadFile(fe.HistoryFile); err == nil {
		origHist, hadHist = b, true
	}
	t.Cleanup(func() {
		if hadHist {
			_ = os.WriteFile(fe.HistoryFile, origHist, 0600)
		} else {
			_ = os.WriteFile(fe.HistoryFile, []byte(""), 0600)
		}
	})

	tmpDir := t.TempDir()
	fsPath := filepath.Join(tmpDir, "filesystem.md")

	sess, err := getOrStartShellSession("ptytest", tmpDir, fsPath)
	if err != nil {
		t.Fatalf("getOrStartShellSession failed: %v", err)
	}
	defer closeShellSession("ptytest")

	waitForText := func(substr string, timeout time.Duration) shellFrame {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			snap := sess.snapshot()
			if strings.Contains(snap.HTML, substr) {
				return snap
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %q in PTY screen; got:\n%s", substr, sess.snapshot().HTML)
		return shellFrame{}
	}

	// 1. Verify fish-specific syntax & persistent state (even if host $SHELL is /bin/sh)
	t.Setenv("SHELL", "/bin/sh")
	if err := sess.WriteInput([]byte("set -gx WB_FISH_VAR webbench_fish_pty\r")); err != nil {
		t.Fatalf("WriteInput failed: %v", err)
	}
	_ = sess.WriteInput([]byte("echo RESULT_$WB_FISH_VAR\r"))
	snap := waitForText("RESULT_webbench_fish_pty", 5*time.Second)
	t.Logf("Initial PTY title=%q subbar=%q", snap.Title, snap.Subbar)
	if !strings.Contains(snap.Title, "fish") {
		t.Fatalf("expected shell title to reflect fish, got %q", snap.Title)
	}

	// Verify project-local config.fish & fish_history live inside ./fish/
	if !fileExists(fe.ConfigFile) {
		t.Fatalf("expected project-local config.fish at %s", fe.ConfigFile)
	}
	_ = sess.WriteInput([]byte("history save\r"))
	time.Sleep(150 * time.Millisecond)
	histBytes, err := os.ReadFile(fe.HistoryFile)
	if err != nil || !strings.Contains(string(histBytes), "WB_FISH_VAR") {
		t.Fatalf("expected project-local fish_history at %s to contain WB_FISH_VAR, got: %q (err=%v)", fe.HistoryFile, string(histBytes), err)
	}

	// 2. Launch a foreground command (sleep) and verify the session reflects the running process,
	// then interrupt it with Ctrl+C (\x03) and verify the shell recovers!
	_ = sess.WriteInput([]byte("sleep 5\r"))
	deadline := time.Now().Add(3 * time.Second)
	sawSleep := false
	for time.Now().Before(deadline) {
		sess.refreshForegroundProcess()
		st := sess.snapshot()
		if strings.Contains(st.Title, "sleep") || strings.Contains(st.Subbar, "sleep") {
			sawSleep = true
			t.Logf("Reflected foreground process: title=%q | membar=%q", st.Title, readMemoryBarLine())
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !sawSleep {
		t.Fatalf("expected shell title/subbar to reflect running foreground 'sleep', got %q", sess.snapshot().Title)
	}

	// Send Ctrl+C to interrupt sleep and verify shell returns to ready state
	_ = sess.WriteInput([]byte{0x03})
	_ = sess.WriteInput([]byte("echo AFTER_SIGINT_OK\r"))
	waitForText("AFTER_SIGINT_OK", 3*time.Second)
}

func TestEmbeddedFrontend(t *testing.T) {
	handler := withTestAuth(t, newHandler(filepath.Join(t.TempDir(), "filesystem.md"), ""))
	for _, path := range []string{"/", "/webbench.css", "/wb.js", "/ui/webbench-ui.css", "/ui/webbench-ui.js", "/vendor-assets/talkdom.min.js", "/fonts/TopazPlus_a1200_v1.0.ttf", "/fonts/Topaz_a1200_v1.0.ttf"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("embedded asset %s: status %d, size %d", path, rec.Code, rec.Body.Len())
		}
	}
}
