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
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func setupFakeNixOSRoot(t *testing.T, withNixOS bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("WEBBENCH_NIXOS_TEST_ROOT", root)
	cfgDir := filepath.Join(root, "nixos-config")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0755); err != nil {
		t.Fatal(err)
	}
	if withNixOS {
		if err := os.WriteFile(filepath.Join(root, "etc", "NIXOS"), []byte(""), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "etc", "os-release"), []byte("PRETTY_NAME=\"NixOS 24.11 (Vicuna)\"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root, cfgDir
}

func TestNixOSDetectionAndGenerations(t *testing.T) {
	_, cfgDir := setupFakeNixOSRoot(t, false)
	if isNixOSHost() {
		t.Fatal("expected isNixOSHost() == false without /etc/NIXOS")
	}
	htmlNoNix := renderNixOSApp(context.Background(), nixosViewState{ConfigDir: cfgDir}).Render()
	if !strings.Contains(htmlNoNix, "NixOS not detected") {
		t.Fatalf("expected non-NixOS banner, got: %s", htmlNoNix)
	}

	root, cfgDir := setupFakeNixOSRoot(t, true)
	if !isNixOSHost() {
		t.Fatal("expected isNixOSHost() == true with /etc/NIXOS")
	}
	profiles := filepath.Join(root, "nix", "var", "nix", "profiles")
	for _, gen := range []struct {
		num int
		ver string
	}{{11, "24.11.100"}, {12, "24.11.200"}} {
		dir := filepath.Join(profiles, "system-"+strconv.Itoa(gen.num)+"-link")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "nixos-version"), []byte(gen.ver+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("system-12-link", filepath.Join(profiles, "system")); err != nil {
		t.Fatal(err)
	}

	gens := scanProfileGenerations(profiles)
	if len(gens) != 2 || gens[0].Generation != 12 || !gens[0].Current || gens[0].NixOSVersion != "24.11.200" {
		t.Fatalf("unexpected generations: %+v", gens)
	}
	if gens[1].Generation != 11 || gens[1].Current {
		t.Fatalf("unexpected older generation: %+v", gens[1])
	}

	htmlNix := renderNixOSApp(context.Background(), nixosViewState{}).Render()
	for _, want := range []string{"Active (/etc/NIXOS detected)", "NixOS 24.11 (Vicuna)", "Generations (2)", "go-git v5 (statically linked)"} {
		if !strings.Contains(htmlNix, want) {
			t.Errorf("missing %q in NixOS UI", want)
		}
	}
}

func TestNixOSGUIConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	in := nixosGUIConfig{
		Hostname:       "amiga-nix",
		Timezone:       "Europe/Istanbul",
		Locale:         "en_US.UTF-8",
		StateVersion:   "24.11",
		Bootloader:     "systemd-boot",
		NetworkManager: true,
		OpenSSH:        true,
		Firewall:       true,
		Docker:         true,
		PipeWire:       true,
		Flakes:         true,
		AllowUnfree:    true,
		AutoUpgrade:    false,
		Packages:       []string{"vim", "git", "htop", "ripgrep"},
	}
	nixSrc := generateNixOSConfig(in, true)
	if err := os.WriteFile(filepath.Join(dir, "configuration.nix"), []byte(nixSrc), 0644); err != nil {
		t.Fatal(err)
	}
	got := parseNixOSGUIConfig(dir)
	if got.Hostname != in.Hostname || got.Timezone != in.Timezone || got.Locale != in.Locale ||
		got.StateVersion != in.StateVersion || got.Bootloader != in.Bootloader ||
		got.Docker != in.Docker || got.PipeWire != in.PipeWire || got.AllowUnfree != in.AllowUnfree ||
		strings.Join(got.Packages, ",") != strings.Join(in.Packages, ",") {
		t.Fatalf("round-trip mismatch:\nwant=%+v\ngot =%+v", in, got)
	}
}

func TestNixOSRebuildArgsValidation(t *testing.T) {
	args, err := buildRebuildArgs("switch", "/etc/nixos#amiga", true, true, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"switch", "--flake /etc/nixos#amiga", "--upgrade", "--impure", "--show-trace"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q missing %q", joined, want)
		}
	}
	if _, err := buildRebuildArgs("rm -rf", "", false, false, false); err == nil {
		t.Fatal("expected invalid action to be rejected")
	}
	if _, err := buildRebuildArgs("switch", "--evil", false, false, false); err == nil {
		t.Fatal("expected flag-like flake target to be rejected")
	}
}

func TestNixOSStaticallyLinkedGitCloneAndPull(t *testing.T) {
	// Ensure no external git binary is needed — override PATH to empty dir!
	t.Setenv("PATH", t.TempDir())

	srcDir := t.TempDir()
	repo, err := gogit.PlainInit(srcDir, false)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	commitFile := func(name, content, msg string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(srcDir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := wt.Add(name); err != nil {
			t.Fatal(err)
		}
		if _, err := wt.Commit(msg, &gogit.CommitOptions{
			Author: &object.Signature{Name: "Amiga", Email: "amiga@nixos.local", When: time.Now()},
		}); err != nil {
			t.Fatal(err)
		}
	}
	commitFile("configuration.nix", "{ ... }: { networking.hostName = \"v1\"; }\n", "initial nixos config")

	cloneDir := filepath.Join(t.TempDir(), "nixos-clone")
	msg, err := cloneNixOSGitRepo(context.Background(), filepath.Join(srcDir, ".git"), "", cloneDir, "")
	if err != nil {
		t.Fatalf("cloneNixOSGitRepo failed: %v", err)
	}
	if !strings.Contains(msg, "Cloned") {
		t.Fatalf("unexpected clone msg: %q", msg)
	}
	st := inspectGitRepo(cloneDir)
	if !st.IsRepo || !st.Clean || len(st.Commits) != 1 || st.Message != "initial nixos config" {
		t.Fatalf("unexpected git status after clone: %+v", st)
	}

	// Push a second commit to srcDir and pull via go-git
	commitFile("configuration.nix", "{ ... }: { networking.hostName = \"v2\"; }\n", "update hostname to v2")
	pullMsg, err := pullNixOSGitRepo(context.Background(), cloneDir, "", "")
	if err != nil {
		t.Fatalf("pullNixOSGitRepo failed: %v", err)
	}
	if !strings.Contains(pullMsg, "Pulled") {
		t.Fatalf("unexpected pull msg: %q", pullMsg)
	}
	gotCfg := parseNixOSGUIConfig(cloneDir)
	if gotCfg.Hostname != "v2" {
		t.Fatalf("expected pulled hostname v2, got %q", gotCfg.Hostname)
	}
}

func TestNixOSActionEndpointsAuthAndSave(t *testing.T) {
	_, cfgDir := setupFakeNixOSRoot(t, true)
	app := newNixOSApp()

	// Unauthenticated POST must be forbidden
	reqUnauth := httptest.NewRequest(http.MethodPost, "/api/apps/nixos/save-file", strings.NewReader("filename=test.nix&content={}"))
	reqUnauth.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recUnauth := httptest.NewRecorder()
	_ = app.Actions["save-file"](recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthenticated action, got %d", recUnauth.Code)
	}

	// Authenticated GUI save
	form := url.Values{
		"config_dir":     {cfgDir},
		"target_file":    {"configuration.nix"},
		"hostname":       {"workbench-nix"},
		"timezone":       {"UTC"},
		"locale":         {"en_US.UTF-8"},
		"state_version":  {"24.11"},
		"bootloader":     {"systemd-boot"},
		"networkmanager": {"true"},
		"openssh":        {"true"},
		"firewall":       {"true"},
		"flakes":         {"true"},
		"packages":       {"vim git"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/apps/nixos/save-gui", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), authCtxKey{}, &AuthSession{UID: strconv.Itoa(os.Geteuid())}))
	_ = req.ParseForm()
	rec := httptest.NewRecorder()
	node := app.Actions["save-gui"](rec, req)
	if !strings.Contains(node.Render(), "Saved ") {
		t.Fatalf("expected Saved notice, got: %s", node.Render())
	}
	data, err := os.ReadFile(filepath.Join(cfgDir, "configuration.nix"))
	if err != nil || !strings.Contains(string(data), `networking.hostName = "workbench-nix";`) {
		t.Fatalf("unexpected written configuration.nix: %v\n%s", err, string(data))
	}
}
