package main

import (
	"archive/zip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSSHAuthorizedKeysRejectsMultilineOptionsAndSymlink(t *testing.T) {
	sshDir := t.TempDir()
	t.Setenv("WEBBENCH_SSH_TEST_DIR", sshDir)

	_, pubBytes, _, err := generateSSHKeyPair("ed25519", "ok@host", "")
	if err != nil {
		t.Fatalf("generateSSHKeyPair: %v", err)
	}
	pub := strings.TrimSpace(string(pubBytes))

	if err := appendAuthorizedKey(pub + "\n" + pub); err == nil {
		t.Fatal("expected multiline authorized_keys payload to be rejected")
	}
	if err := appendAuthorizedKey(`command="/bin/sh -c id" ` + pub); err == nil {
		t.Fatal("expected authorized_keys options to be rejected")
	}

	// Symlink target must be rejected
	outside := filepath.Join(t.TempDir(), "outside")
	_ = os.WriteFile(outside, []byte("keep"), 0o600)
	akPath := filepath.Join(sshDir, "authorized_keys")
	if err := os.Symlink(outside, akPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := appendAuthorizedKey(pub); err == nil {
		t.Fatal("expected symlink authorized_keys to be rejected")
	}
	_ = os.Remove(akPath)

	// Valid single-line key succeeds with 0600 permissions
	if err := appendAuthorizedKey(pub); err != nil {
		t.Fatalf("valid appendAuthorizedKey failed: %v", err)
	}
	info, err := os.Stat(akPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 authorized_keys, got err=%v mode=%v", err, info)
	}
}

func TestSSHSudoUsesFreshAuthAndEndOfOptions(t *testing.T) {
	binDir := t.TempDir()
	argvLog := filepath.Join(binDir, "argv.txt")
	fakeSudo := `#!/bin/sh
echo "$*" > "` + argvLog + `"
IFS= read -r pw
echo "ok"
`
	if err := os.WriteFile(filepath.Join(binDir, "sudo"), []byte(fakeSudo), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	if _, err := runSudoSSHService(context.Background(), "restart", "pw"); err != nil {
		t.Fatalf("runSudoSSHService: %v", err)
	}
	argvBytes, _ := os.ReadFile(argvLog)
	argv := string(argvBytes)
	if !strings.Contains(argv, "-k") || !strings.Contains(argv, "--") {
		t.Fatalf("expected -k and -- in sudo args, got %q", argv)
	}
}

func TestPickerAndWBTaskSignalRequireOwnerSession(t *testing.T) {
	rec := httptest.NewRecorder()
	pickerHandler(rec, httptest.NewRequest(http.MethodGet, "/api/picker?path=/", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthenticated pickerHandler, got %d", rec.Code)
	}

	app := newWBTaskApp()
	recSig := httptest.NewRecorder()
	_ = app.Actions["signal"](recSig, httptest.NewRequest(http.MethodPost, "/api/apps/wbtask/signal?pid=99999&sig=TERM", nil))
	if recSig.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthenticated wbtask signal, got %d", recSig.Code)
	}
}

func TestUnpackerRejectsFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe.tar")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	if _, err := unpackArchive(fifo, ""); err == nil {
		t.Fatal("expected unpackArchive to reject FIFO")
	}
}

func TestExtractZipSafeBlocksEscapingSymlink(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "evil.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	hdr := &zip.FileHeader{Name: "escape"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("../../etc/passwd"))
	_ = zw.Close()
	_ = f.Close()

	if err := extractZipSafe(zipPath, filepath.Join(dir, "out"), nil); err == nil {
		t.Fatal("expected extractZipSafe to reject escaping symlink")
	}
}

func TestDockerGetValidatesContext(t *testing.T) {
	binDir := t.TempDir()
	fakeDocker := `#!/bin/sh
if [ "$1" = "context" ] && [ "$2" = "ls" ]; then
  echo '{"Name":"default","DockerEndpoint":"unix:///var/run/docker.sock","Current":true}'
  exit 0
fi
echo "UNEXPECTED ARGS: $*" >&2
exit 1
`
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(fakeDocker), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	html := renderDocker(context.Background(), "--host=tcp://127.0.0.1:2375", "").Render()
	if !strings.Contains(html, "Unknown Docker context") {
		t.Fatalf("expected unknown Docker context alert on GET, got:\n%s", html)
	}
}

func TestNixFilenameAndWBCodePrivatePermissions(t *testing.T) {
	for _, bad := range []string{"foo;evil.nix", "a|b.nix", "-flag.nix", "a:b.nix"} {
		if _, err := validateNixFilename(bad); err == nil {
			t.Fatalf("expected validateNixFilename(%q) to fail", bad)
		}
	}

	root := t.TempDir()
	p, err := ensureWBCodeStorage(root)
	if err != nil {
		t.Fatalf("ensureWBCodeStorage: %v", err)
	}
	for _, file := range []string{p.SettingsFile, p.StateFile} {
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 for %s, got err=%v mode=%v", file, err, info)
		}
	}
}

func TestWBOpusRenameNoOverwriteAndHomeDeleteGuard(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	_ = os.WriteFile(a, []byte("a"), 0o600)
	_ = os.WriteFile(b, []byte("b"), 0o600)

	if _, _, err := executeWBOpusOp(wbOpusOpRequest{Op: "rename", Items: []string{a}, Arg: "b.txt"}); err == nil {
		t.Fatal("expected WBOpus rename to refuse overwriting existing destination")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if _, _, err := executeWBOpusOp(wbOpusOpRequest{Op: "delete", Items: []string{home}}); err == nil {
			t.Fatal("expected WBOpus delete to refuse deleting home directory")
		}
	}
}
