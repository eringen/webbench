package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mustTestOwnerUser(t *testing.T) *user.User {
	t.Helper()
	if u, err := user.Current(); err == nil && u != nil {
		return u
	}
	return &user.User{
		Username: "testowner",
		Uid:      strconv.Itoa(os.Geteuid()),
		Gid:      strconv.Itoa(os.Getegid()),
		HomeDir:  t.TempDir(),
	}
}

func withTestAuth(t *testing.T, h http.Handler) http.Handler {
	t.Helper()
	u := mustTestOwnerUser(t)
	sess, err := createAuthSession(u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { destroySession(sess.Token) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "127.0.0.1:42424"
		if r.Host == "" {
			r.Host = "127.0.0.1:8080"
		}
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.Token})
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			r.Header.Set("Origin", "http://"+r.Host)
			r.Header.Set(csrfHeaderName, sess.CSRFToken)
		}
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

	// 1. Test POST /api/rescan writes filesystem.md AND returns rendered wbui desktop icons
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/rescan", nil))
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

	// 5. Test Webbench UI SDK built-in apps (/api/apps/sysmon & /api/apps/gadtools)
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

	authSess, err := createAuthSession(mustTestOwnerUser(t))
	if err != nil {
		t.Fatal(err)
	}
	defer destroySession(authSess.Token)

	// Finding 1 check: parent server secret must NOT leak into child shell environment!
	t.Setenv("WB_PARENT_DAEMON_SECRET", "top_secret_999")

	sess, err := getOrStartShellSession(authSess, "ptytest", tmpDir, fsPath)
	if err != nil {
		t.Fatalf("getOrStartShellSession failed: %v", err)
	}
	defer closeShellSession(authSess.Token, "ptytest")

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

	t.Setenv("SHELL", "/bin/sh")
	if err := sess.WriteInput([]byte("set -gx WB_FISH_VAR webbench_fish_pty\r")); err != nil {
		t.Fatalf("WriteInput failed: %v", err)
	}
	_ = sess.WriteInput([]byte("echo \"CHK:$WB_FISH_VAR:SEC=$WB_PARENT_DAEMON_SECRET:\"\r"))
	snap := waitForText("CHK:webbench_fish_pty:SEC=:", 5*time.Second)
	if strings.Contains(snap.HTML, "top_secret_999") {
		t.Fatalf("parent daemon secret leaked into child shell environment!")
	}
	t.Logf("Initial PTY title=%q subbar=%q", snap.Title, snap.Subbar)

	if !fileExists(fe.ConfigFile) {
		t.Fatalf("expected project-local config.fish at %s", fe.ConfigFile)
	}
	_ = sess.WriteInput([]byte("history save\r"))
	time.Sleep(150 * time.Millisecond)
	histBytes, err := os.ReadFile(fe.HistoryFile)
	if err != nil || !strings.Contains(string(histBytes), "WB_FISH_VAR") {
		t.Fatalf("expected project-local fish_history at %s to contain WB_FISH_VAR", fe.HistoryFile)
	}

	// Launch foreground command (sleep) and verify reflection + Ctrl+C recovery
	_ = sess.WriteInput([]byte("sleep 5\r"))
	deadline := time.Now().Add(3 * time.Second)
	sawSleep := false
	for time.Now().Before(deadline) {
		sess.refreshForegroundProcess()
		st := sess.snapshot()
		if strings.Contains(st.Title, "sleep") || strings.Contains(st.Subbar, "sleep") {
			sawSleep = true
			t.Logf("Reflected foreground process: title=%q | membar=%q", st.Title, readMemoryBarLine(authSess.Token))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !sawSleep {
		t.Fatalf("expected shell title/subbar to reflect running foreground 'sleep', got %q", sess.snapshot().Title)
	}

	_ = sess.WriteInput([]byte{0x03})
	_ = sess.WriteInput([]byte("echo AFTER_SIGINT_OK\r"))
	waitForText("AFTER_SIGINT_OK", 3*time.Second)
}

func TestEmbeddedFrontend(t *testing.T) {
	handler := withTestAuth(t, newHandler(filepath.Join(t.TempDir(), "filesystem.md"), ""))
	for _, path := range []string{"/", "/webbench.css", "/wb.js", "/ui/wb-csrf.js", "/ui/wb-theme.js", "/ui/webbench-ui.css", "/ui/webbench-ui.js", "/vendor-assets/talkdom.min.js", "/fonts/TopazPlus_a1200_v1.0.ttf", "/fonts/Topaz_a1200_v1.0.ttf"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("embedded asset %s: status %d, size %d", path, rec.Code, rec.Body.Len())
		}
	}

	// Dark colour scheme: palette defined, menu toggle present, theme bootstrap public on login page
	css, _ := frontendFiles.ReadFile("webbench.css")
	idx, _ := frontendFiles.ReadFile("index.html")
	if !strings.Contains(string(css), `:root[data-theme="dark"]`) {
		t.Error("webbench.css missing dark palette")
	}
	if !strings.Contains(string(idx), `sender="desktop wb-theme: toggle;`) || !strings.Contains(string(idx), `<script src="ui/wb-theme.js">`) {
		t.Error("index.html missing Dark Mode menu item or theme bootstrap")
	}
	if !isPublicLoginAsset("/ui/wb-theme.js") {
		t.Error("wb-theme.js must load on the login page")
	}
}

func TestMultiViewImageViewing(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "sample.png")
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	txtPath := filepath.Join(tmp, "note.txt")
	_ = os.WriteFile(txtPath, []byte("hello"), 0o600)

	fsPath := filepath.Join(tmp, "filesystem.md")
	_ = os.WriteFile(fsPath, []byte("# Webbench\n\n## Drive: TestVol\n- icon: hdd\n- realpath: "+tmp+"\n"), 0o600)
	handler := withTestAuth(t, newHandler(fsPath, ""))

	// /api/open renders MultiView image stage + Fit/1:1 button for PNG files
	recOpen := httptest.NewRecorder()
	handler.ServeHTTP(recOpen, httptest.NewRequest(http.MethodGet, "/api/open?path="+url.QueryEscape("TestVol/sample.png"), nil))
	if recOpen.Code != http.StatusOK {
		t.Fatalf("GET /api/open image status = %d", recOpen.Code)
	}
	openBody := recOpen.Body.String()
	if !strings.Contains(openBody, `class="wb-multiview-img"`) || !strings.Contains(openBody, `data-mv-busy`) || !strings.Contains(openBody, `/api/file/raw?path=`) || !strings.Contains(openBody, `data-mv-zoom`) {
		t.Fatalf("expected MultiView image viewer markup with busy overlay:\n%s", openBody)
	}

	// /api/file/raw serves PNG with image/png and sandbox CSP
	recRaw := httptest.NewRecorder()
	handler.ServeHTTP(recRaw, httptest.NewRequest(http.MethodGet, "/api/file/raw?path="+url.QueryEscape(imgPath), nil))
	if recRaw.Code != http.StatusOK || recRaw.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET /api/file/raw status=%d ct=%q", recRaw.Code, recRaw.Header().Get("Content-Type"))
	}
	if !strings.Contains(recRaw.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("expected sandbox CSP on /api/file/raw, got %q", recRaw.Header().Get("Content-Security-Policy"))
	}
	if recRaw.Body.Len() != len(pngBytes) {
		t.Fatalf("expected %d bytes, got %d", len(pngBytes), recRaw.Body.Len())
	}

	// /api/file/raw rejects non-image files
	recTxt := httptest.NewRecorder()
	handler.ServeHTTP(recTxt, httptest.NewRequest(http.MethodGet, "/api/file/raw?path="+url.QueryEscape(txtPath), nil))
	if recTxt.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-image file, got %d", recTxt.Code)
	}

	// /api/file/download serves any regular file as an attachment and rejects directories
	recDL := httptest.NewRecorder()
	handler.ServeHTTP(recDL, httptest.NewRequest(http.MethodGet, "/api/file/download?path="+url.QueryEscape(txtPath), nil))
	if recDL.Code != http.StatusOK || recDL.Body.String() != "hello" {
		t.Fatalf("GET /api/file/download status=%d body=%q", recDL.Code, recDL.Body.String())
	}
	if cd := recDL.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "note.txt") {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
	recHead := httptest.NewRecorder()
	handler.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, "/api/file/download?path="+url.QueryEscape(txtPath), nil))
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 {
		t.Fatalf("HEAD /api/file/download status=%d len=%d", recHead.Code, recHead.Body.Len())
	}
	recDir := httptest.NewRecorder()
	handler.ServeHTTP(recDir, httptest.NewRequest(http.MethodGet, "/api/file/download?path="+url.QueryEscape(tmp), nil))
	if recDir.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for directory download, got %d", recDir.Code)
	}

	// Drawer window includes Upload button and /api/file/upload writes files safely
	recDrawer := httptest.NewRecorder()
	handler.ServeHTTP(recDrawer, httptest.NewRequest(http.MethodGet, "/api/open?path=TestVol", nil))
	if recDrawer.Code != http.StatusOK || !strings.Contains(recDrawer.Body.String(), "fs-upload:") {
		t.Fatalf("expected Upload button in drawer window: status=%d", recDrawer.Code)
	}
	recUp := httptest.NewRecorder()
	handler.ServeHTTP(recUp, httptest.NewRequest(http.MethodPost, "/api/file/upload?dir="+url.QueryEscape(tmp)+"&name=uploaded.txt", strings.NewReader("payload-123")))
	if recUp.Code != http.StatusOK || recUp.Header().Get("X-TalkDOM-Trigger") == "" {
		t.Fatalf("POST /api/file/upload failed: status=%d body=%q", recUp.Code, recUp.Body.String())
	}
	gotUp, err := os.ReadFile(filepath.Join(tmp, "uploaded.txt"))
	if err != nil || string(gotUp) != "payload-123" {
		t.Fatalf("uploaded file mismatch: %q err=%v", string(gotUp), err)
	}
	recBadName := httptest.NewRecorder()
	handler.ServeHTTP(recBadName, httptest.NewRequest(http.MethodPost, "/api/file/upload?dir="+url.QueryEscape(tmp)+"&name=../escape.txt", strings.NewReader("bad")))
	if recBadName.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal upload name, got %d", recBadName.Code)
	}
}
