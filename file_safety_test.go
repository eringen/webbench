package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type interruptedBody struct{}

func (interruptedBody) Read(p []byte) (int, error) { return copy(p, "partial"), io.ErrUnexpectedEOF }

func TestRejectedWritesLeaveFilesUntouched(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "keep.txt")
	h := withTestAuth(t, newHandler(filepath.Join(root, "filesystem.md"), ""))
	for _, endpoint := range []string{"/api/fs/op?op=write&path=", "/api/wbcode/file?path="} {
		for _, broken := range []bool{false, true} {
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			var body io.Reader = strings.NewReader(strings.Repeat("x", 4*1024*1024+1))
			want := http.StatusRequestEntityTooLarge
			if broken {
				body = interruptedBody{}
				want = http.StatusBadRequest
			}
			r := httptest.NewRequest(http.MethodPost, endpoint+url.QueryEscape(path), body)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Errorf("%s broken=%v status=%d", endpoint, broken, w.Code)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "original" {
				t.Fatalf("rejected write changed file: %q %v", data, err)
			}
		}
	}
}

func TestShellRejectsIncompleteInputBeforeCreatingProcess(t *testing.T) {
	h := withTestAuth(t, newHandler(filepath.Join(t.TempDir(), "filesystem.md"), ""))
	ptySessionsMu.Lock()
	before := len(ptySessions)
	ptySessionsMu.Unlock()
	for _, body := range []io.Reader{strings.NewReader(strings.Repeat("x", 64*1024+1)), interruptedBody{}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/shell/input?id=rejected-input", body))
		if w.Code != 400 && w.Code != 413 {
			t.Fatalf("incomplete shell input status=%d", w.Code)
		}
	}
	ptySessionsMu.Lock()
	after := len(ptySessions)
	ptySessionsMu.Unlock()
	if before != after {
		t.Fatal("rejected input created shell")
	}
}

func TestRegularFileSafety(t *testing.T) {
	root := t.TempDir()
	fifo := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fifo, "/dev/null", root} {
		if f, err := openRegularFile(path); err == nil {
			f.Close()
			t.Errorf("opened nonregular file %s", path)
		}
		if err := writeRegularFile(path, []byte("no")); err == nil {
			t.Errorf("wrote nonregular file %s", path)
		}
	}
	path := filepath.Join(root, "private")
	if err := writeRegularFile(path, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("unsafe permissions: %v %v", st, err)
	}
	if _, err := readRegularFile(path, 4); err == nil {
		t.Error("oversized file accepted")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := writeRegularFile(link, []byte("edited")); err != nil {
		t.Fatal(err)
	}
	if data, err := readRegularFile(path, 6); err != nil || string(data) != "edited" {
		t.Fatalf("symlink edit failed: %q %v", data, err)
	}
}

func TestMetadataDoesNotFollowPredictableTempSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "filesystem.md")
	victim := filepath.Join(root, "private")
	if err := os.WriteFile(victim, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, target+".tmp"); err != nil {
		t.Fatal(err)
	}
	if err := syncFilesystemMD(target); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "keep" {
		t.Fatalf("metadata clobbered symlink target: %q %v", data, err)
	}
}

func TestJSONRejectsTrailingOrOversizedData(t *testing.T) {
	for _, body := range []string{`{} {}`, "{}" + strings.Repeat(" ", 100)} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		var value map[string]any
		if decodeRequestJSON(w, r, 16, &value) {
			t.Fatal("accepted incomplete JSON request")
		}
	}
}

func TestCopyAndArchiveDoNotOverwriteOrIncludeThemselves(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "source")
	dst := filepath.Join(root, "existing")
	if err := os.WriteFile(src, []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := wbOpusCopyEntry(src, dst); err == nil {
		t.Fatal("copy overwrote destination")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(dst, link); err != nil {
		t.Fatal(err)
	}
	if err := wbOpusCopyEntry(src, link); err == nil {
		t.Fatal("copy followed destination symlink")
	}
	for _, archive := range []func([]string, string) (int, error){wbOpusCreateZip, wbOpusCreateTarGZ} {
		if _, err := archive([]string{src}, dst); err == nil {
			t.Fatal("archive overwrote destination")
		}
		if _, err := archive([]string{root}, filepath.Join(root, "self.zip")); err == nil {
			t.Fatal("archive accepted output inside input directory")
		}
	}
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "keep" {
		t.Fatalf("destination changed: %q %v", data, err)
	}
}
