package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestSSHKeyGenerationAllTypes(t *testing.T) {
	for _, tc := range []struct {
		keyType    string
		passphrase string
		wantPrefix string
	}{
		{"ed25519", "", "ssh-ed25519 "},
		{"ed25519", "secret-pass", "ssh-ed25519 "},
		{"ecdsa-256", "", "ecdsa-sha2-nistp256 "},
		{"ecdsa-384", "", "ecdsa-sha2-nistp384 "},
		{"rsa-2048", "", "ssh-rsa "},
	} {
		t.Run(tc.keyType+"_"+tc.passphrase, func(t *testing.T) {
			priv, pub, fp, err := generateSSHKeyPair(tc.keyType, "test@amiga", tc.passphrase)
			if err != nil {
				t.Fatalf("generateSSHKeyPair(%s): %v", tc.keyType, err)
			}
			if !strings.HasPrefix(string(pub), tc.wantPrefix) || !strings.Contains(string(pub), "test@amiga") {
				t.Fatalf("unexpected pub key: %q", string(pub))
			}
			if !strings.HasPrefix(fp, "SHA256:") {
				t.Fatalf("unexpected fingerprint: %q", fp)
			}
			if tc.passphrase == "" {
				if _, err := ssh.ParseRawPrivateKey(priv); err != nil {
					t.Fatalf("ParseRawPrivateKey failed: %v", err)
				}
			} else {
				if _, err := ssh.ParseRawPrivateKey(priv); err == nil {
					t.Fatal("expected passphrase-protected key to fail without passphrase")
				}
				if _, err := ssh.ParseRawPrivateKeyWithPassphrase(priv, []byte(tc.passphrase)); err != nil {
					t.Fatalf("ParseRawPrivateKeyWithPassphrase failed: %v", err)
				}
			}
		})
	}
}

func TestSSHManagerCreateGroupAuthorizeAndDelete(t *testing.T) {
	sshDir := t.TempDir()
	t.Setenv("WEBBENCH_SSH_TEST_DIR", sshDir)
	app := newSSHManagerApp()

	ownerCtx := context.WithValue(context.Background(), authCtxKey{}, &AuthSession{UID: strconv.Itoa(os.Geteuid())})

	// Unauthenticated POST must be forbidden
	reqUnauth := httptest.NewRequest(http.MethodPost, "/api/apps/sshman/create-key", strings.NewReader("name=test"))
	reqUnauth.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recUnauth := httptest.NewRecorder()
	_ = app.Actions["create-key"](recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthenticated create-key, got %d", recUnauth.Code)
	}

	// Create key in named group "work"
	form := url.Values{
		"name":     {"id_prod"},
		"group":    {"work"},
		"key_type": {"ed25519"},
		"comment":  {"ops@work"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/apps/sshman/create-key", strings.NewReader(form.Encode())).WithContext(ownerCtx)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = req.ParseForm()
	rec := httptest.NewRecorder()
	html := app.Actions["create-key"](rec, req).Render()
	if !strings.Contains(html, "Created ed25519 key work/id_prod") || !strings.Contains(html, "Public Key Inspector: work/id_prod") {
		t.Fatalf("unexpected create-key HTML:\n%s", html)
	}

	privPath := filepath.Join(sshDir, "groups", "work", "id_prod")
	info, err := os.Stat(privPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 private key at %s, got err=%v mode=%v", privPath, err, info)
	}

	keys, groups := listAllSSHKeys()
	if len(keys) != 1 || keys[0].RelID != "work/id_prod" || len(groups) != 2 {
		t.Fatalf("unexpected keys=%+v groups=%v", keys, groups)
	}

	// Authorize the key into authorized_keys
	reqAuth := httptest.NewRequest(http.MethodPost, "/api/apps/sshman/authorize?id="+url.QueryEscape("work/id_prod"), nil).WithContext(ownerCtx)
	recAuth := httptest.NewRecorder()
	_ = app.Actions["authorize"](recAuth, reqAuth)
	ak := listAuthorizedKeys()
	if len(ak) != 1 || ak[0].Comment != "ops@work" {
		t.Fatalf("unexpected authorized_keys: %+v", ak)
	}

	// Delete the key
	reqDel := httptest.NewRequest(http.MethodPost, "/api/apps/sshman/delete-key?id="+url.QueryEscape("work/id_prod"), nil).WithContext(ownerCtx)
	recDel := httptest.NewRecorder()
	_ = app.Actions["delete-key"](recDel, reqDel)
	if fileExists(privPath) || fileExists(privPath+".pub") {
		t.Fatal("expected deleted key files to be removed")
	}
}

func TestSSHSudoServiceRestartPassesPasswordOnStdinOnly(t *testing.T) {
	if _, err := sshServiceCommandArgs("linux", "rm -rf", true); err == nil {
		t.Fatal("expected invalid service action to fail")
	}
	args, err := sshServiceCommandArgs("darwin", "restart", false)
	if err != nil || len(args) < 3 || args[0] != "launchctl" {
		t.Fatalf("unexpected darwin restart args: %v %v", args, err)
	}

	binDir := t.TempDir()
	stdinLog := filepath.Join(binDir, "stdin.txt")
	argvLog := filepath.Join(binDir, "argv.txt")
	fakeSudo := `#!/bin/sh
echo "$*" > "` + argvLog + `"
IFS= read -r pw
printf '%s\n' "$pw" > "` + stdinLog + `"
echo "sshd restarted ok"
`
	if err := os.WriteFile(filepath.Join(binDir, "sudo"), []byte(fakeSudo), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	out, err := runSudoSSHService(context.Background(), "restart", "my-secret-pw")
	if err != nil || !strings.Contains(out, "sshd restarted ok") {
		t.Fatalf("runSudoSSHService failed: out=%q err=%v", out, err)
	}
	argvBytes, _ := os.ReadFile(argvLog)
	if strings.Contains(string(argvBytes), "my-secret-pw") {
		t.Fatalf("password leaked into sudo argv: %q", string(argvBytes))
	}
	stdinBytes, _ := os.ReadFile(stdinLog)
	if strings.TrimSpace(string(stdinBytes)) != "my-secret-pw" {
		t.Fatalf("expected password on sudo stdin, got %q", string(stdinBytes))
	}
}
