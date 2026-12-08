package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func postWBOpusOp(t *testing.T, handler http.Handler, req wbOpusOpRequest) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(req)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/wbopus/op", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, r)
	return rec
}

func TestWBOpusAppAndList(t *testing.T) {
	tmp := t.TempDir()
	_ = os.Mkdir(filepath.Join(tmp, "SubDrawer"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "alpha.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "beta.bin"), []byte("0123456789"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, ".hidden"), []byte("secret"), 0o644)

	fsPath := filepath.Join(t.TempDir(), "filesystem.md")
	handler := withTestAuth(t, newHandler(fsPath, ""))

	// App renders dual panes and command bank
	recApp := httptest.NewRecorder()
	handler.ServeHTTP(recApp, httptest.NewRequest(http.MethodGet, "/api/apps/wbopus", nil))
	if recApp.Code != http.StatusOK {
		t.Fatalf("GET /api/apps/wbopus status = %d", recApp.Code)
	}
	body := recApp.Body.String()
	for _, want := range []string{`data-wbopus`, `data-opus-pane="left"`, `data-opus-pane="right"`, `data-opus-cmd="copy"`, `data-opus-cmd="archive"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in WBOpus markup", want)
		}
	}

	// List directory without dotfiles, sorted by size
	recList := httptest.NewRecorder()
	handler.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/api/wbopus/list?path="+url.QueryEscape(tmp)+"&sort=size&dotfiles=0", nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("GET /api/wbopus/list status = %d %s", recList.Code, recList.Body.String())
	}
	var list wbOpusListResponse
	if err := json.Unmarshal(recList.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Entries) != 3 || !list.Entries[0].IsDir || list.Entries[1].Name != "beta.bin" {
		t.Fatalf("unexpected entries order: %+v", list.Entries)
	}

	// With dotfiles=1 includes .hidden
	recDots := httptest.NewRecorder()
	handler.ServeHTTP(recDots, httptest.NewRequest(http.MethodGet, "/api/wbopus/list?path="+url.QueryEscape(tmp)+"&dotfiles=1", nil))
	if !strings.Contains(recDots.Body.String(), `".hidden"`) {
		t.Fatalf("expected .hidden with dotfiles=1")
	}
}

func TestWBOpusFileOperationsAndSafety(t *testing.T) {
	srcDir := filepath.Join(t.TempDir(), "src")
	dstDir := filepath.Join(t.TempDir(), "dst")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)

	fsPath := filepath.Join(t.TempDir(), "filesystem.md")
	handler := withTestAuth(t, newHandler(fsPath, ""))

	// MakeDir & Touch
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "mkdir", SrcDir: srcDir, Arg: "Docs"}); rec.Code != http.StatusOK {
		t.Fatalf("mkdir failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "touch", SrcDir: filepath.Join(srcDir, "Docs"), Arg: "readme.txt"}); rec.Code != http.StatusOK {
		t.Fatalf("touch failed: %d %s", rec.Code, rec.Body.String())
	}
	readmePath := filepath.Join(srcDir, "Docs", "readme.txt")
	_ = os.WriteFile(readmePath, []byte("Amiga Directory Opus"), 0o644)

	// Recursive Copy (Docs -> dst)
	docsPath := filepath.Join(srcDir, "Docs")
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "copy", SrcDir: srcDir, DstDir: dstDir, Items: []string{docsPath}}); rec.Code != http.StatusOK {
		t.Fatalf("copy failed: %d %s", rec.Code, rec.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(dstDir, "Docs", "readme.txt")); err != nil || string(b) != "Amiga Directory Opus" {
		t.Fatalf("copied content mismatch: %q err=%v", string(b), err)
	}

	// Self-copy guard must reject copying Docs into Docs/sub
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "copy", SrcDir: srcDir, DstDir: docsPath, Items: []string{docsPath}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for copying directory into itself, got %d", rec.Code)
	}

	// Copy As
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "copy-as", SrcDir: docsPath, DstDir: dstDir, Items: []string{readmePath}, Arg: "renamed-copy.txt"}); rec.Code != http.StatusOK {
		t.Fatalf("copy-as failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dstDir, "renamed-copy.txt")); err != nil {
		t.Fatalf("copy-as target missing: %v", err)
	}

	// Rename
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "rename", SrcDir: dstDir, Items: []string{filepath.Join(dstDir, "renamed-copy.txt")}, Arg: "notes.txt"}); rec.Code != http.StatusOK {
		t.Fatalf("rename failed: %d %s", rec.Code, rec.Body.String())
	}

	// Move
	notesDst := filepath.Join(dstDir, "notes.txt")
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "move", SrcDir: dstDir, DstDir: srcDir, Items: []string{notesDst}}); rec.Code != http.StatusOK {
		t.Fatalf("move failed: %d %s", rec.Code, rec.Body.String())
	}
	movedNotes := filepath.Join(srcDir, "notes.txt")
	if _, err := os.Stat(movedNotes); err != nil {
		t.Fatalf("moved file missing: %v", err)
	}

	// Chmod
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "chmod", SrcDir: srcDir, Items: []string{movedNotes}, Arg: "0755"}); rec.Code != http.StatusOK {
		t.Fatalf("chmod failed: %d %s", rec.Code, rec.Body.String())
	}
	if st, err := os.Stat(movedNotes); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("expected mode 0755, got %v err=%v", st.Mode().Perm(), err)
	}
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "chmod", SrcDir: srcDir, Items: []string{movedNotes}, Arg: "9999"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid octal mode, got %d", rec.Code)
	}

	// GetSizes
	recSz := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "getsizes", SrcDir: srcDir, Items: []string{docsPath}})
	if recSz.Code != http.StatusOK {
		t.Fatalf("getsizes failed: %d %s", recSz.Code, recSz.Body.String())
	}
	var szResp wbOpusOpResponse
	_ = json.Unmarshal(recSz.Body.Bytes(), &szResp)
	if szResp.Sizes[docsPath] != int64(len("Amiga Directory Opus")) {
		t.Fatalf("unexpected dir size: %+v", szResp.Sizes)
	}

	// Read & HexRead
	recRead := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "read", Items: []string{movedNotes}})
	if recRead.Code != http.StatusOK || !strings.Contains(recRead.Body.String(), "Amiga Directory Opus") {
		t.Fatalf("read failed: %d %s", recRead.Code, recRead.Body.String())
	}
	recHex := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "hexread", Items: []string{movedNotes}})
	if recHex.Code != http.StatusOK || !strings.Contains(recHex.Body.String(), "41 6d 69 67 61") {
		t.Fatalf("hexread failed: %d %s", recHex.Code, recHex.Body.String())
	}

	// Archive (.zip and .tar.gz)
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "archive", SrcDir: srcDir, DstDir: dstDir, Items: []string{docsPath, movedNotes}, Arg: "bundle.zip"}); rec.Code != http.StatusOK {
		t.Fatalf("zip archive failed: %d %s", rec.Code, rec.Body.String())
	}
	zr, err := zip.OpenReader(filepath.Join(dstDir, "bundle.zip"))
	if err != nil {
		t.Fatalf("open created zip: %v", err)
	}
	if len(zr.File) < 2 {
		t.Fatalf("expected at least 2 zip entries, got %d", len(zr.File))
	}
	_ = zr.Close()

	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "archive", SrcDir: srcDir, DstDir: dstDir, Items: []string{movedNotes}, Arg: "bundle.tar.gz"}); rec.Code != http.StatusOK {
		t.Fatalf("tar.gz archive failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dstDir, "bundle.tar.gz")); err != nil {
		t.Fatalf("tar.gz missing: %v", err)
	}

	// Delete & root safety guard
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "delete", Items: []string{"/"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when attempting to delete /, got %d", rec.Code)
	}
	if rec := postWBOpusOp(t, handler, wbOpusOpRequest{Op: "delete", Items: []string{movedNotes}}); rec.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(movedNotes); !os.IsNotExist(err) {
		t.Fatal("expected deleted file to be removed")
	}
}
