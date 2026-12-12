package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/plumbing/transport/server"

	"webbench/pkg/wbui"
)

func init() {
	// Ensure even local file:// clones/pulls use pure-Go go-git without spawning external git-upload-pack.
	client.InstallProtocol("file", server.NewClient(server.NewFilesystemLoader(osfs.New("/"))))
}

const nixosReceiver = "wb-nixos-content"

var (
	nixPkgIdentRe   = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
	nixFlakeRe      = regexp.MustCompile(`^[a-zA-Z0-9_./:#@+-]+$`)
	nixGenLinkRe    = regexp.MustCompile(`^system-(\d+)-link$`)
	nixStrAttrRe    = func(attr string) *regexp.Regexp { return regexp.MustCompile(regexp.QuoteMeta(attr) + `\s*=\s*"([^"]*)"\s*;`) }
	nixBoolAttrRe   = func(attr string) *regexp.Regexp { return regexp.MustCompile(regexp.QuoteMeta(attr) + `\s*=\s*(true|false)\s*;`) }
	nixPkgBlockRe   = regexp.MustCompile(`(?s)environment\.systemPackages\s*=\s*(?:with\s+pkgs\s*;\s*)?\[(.*?)\]\s*;`)
	nixFlakeFeatRe  = regexp.MustCompile(`experimental-features\s*=\s*\[[^\]]*flakes[^\]]*\]`)
	nixStateVerRe   = nixStrAttrRe("system.stateVersion")
	nixHostNameRe   = nixStrAttrRe("networking.hostName")
	nixTimeZoneRe   = nixStrAttrRe("time.timeZone")
	nixLocaleRe     = nixStrAttrRe("i18n.defaultLocale")
	nixNetMgrRe     = nixBoolAttrRe("networking.networkmanager.enable")
	nixOpenSSHRe    = nixBoolAttrRe("services.openssh.enable")
	nixFirewallRe   = nixBoolAttrRe("networking.firewall.enable")
	nixDockerRe     = nixBoolAttrRe("virtualisation.docker.enable")
	nixPipewireRe   = nixBoolAttrRe("services.pipewire.enable")
	nixUnfreeRe     = nixBoolAttrRe("nixpkgs.config.allowUnfree")
	nixAutoUpgRe    = nixBoolAttrRe("system.autoUpgrade.enable")
	nixSystemdBootR = nixBoolAttrRe("boot.loader.systemd-boot.enable")
	nixGrubRe       = nixBoolAttrRe("boot.loader.grub.enable")
)

type nixosGUIConfig struct {
	Hostname       string
	Timezone       string
	Locale         string
	StateVersion   string
	Bootloader     string
	NetworkManager bool
	OpenSSH        bool
	Firewall       bool
	Docker         bool
	PipeWire       bool
	Flakes         bool
	AllowUnfree    bool
	AutoUpgrade    bool
	Packages       []string
}

type nixosGeneration struct {
	Generation           int    `json:"generation"`
	Date                 string `json:"date"`
	NixOSVersion         string `json:"nixosVersion"`
	KernelVersion        string `json:"kernelVersion"`
	ConfigurationRev     string `json:"configurationRevision"`
	Current              bool   `json:"current"`
}

type nixosGitStatus struct {
	IsRepo    bool
	Branch    string
	Commit    string
	Message   string
	RemoteURL string
	Clean     bool
	Commits   [][]string
	Error     string
}

type nixosViewState struct {
	Tab        string
	ConfigDir  string
	ActiveFile string
	Notice     string
	Error      string
	Output     string
}

func newNixOSApp() *wbui.App {
	return &wbui.App{
		ID:      "nixos",
		Name:    "NixOS Config",
		Icon:    "prefs",
		Width:   780,
		Height:  560,
		Comment: "NixOS configuration GUI, generations, rebuild & embedded Git",
		Render: func(r *http.Request) wbui.Node {
			st := nixosViewState{
				Tab:        r.URL.Query().Get("tab"),
				ConfigDir:  r.URL.Query().Get("dir"),
				ActiveFile: r.URL.Query().Get("file"),
			}
			return wbui.Receiver(nixosReceiver, renderNixOSApp(r.Context(), st))
		},
		Views: map[string]func(r *http.Request) wbui.Node{
			"view": func(r *http.Request) wbui.Node {
				st := nixosViewState{
					Tab:        r.URL.Query().Get("tab"),
					ConfigDir:  r.URL.Query().Get("dir"),
					ActiveFile: r.URL.Query().Get("file"),
				}
				return renderNixOSApp(r.Context(), st)
			},
		},
		Actions: map[string]wbui.ActionFunc{
			"rebuild":          nixosActionRebuild,
			"save-gui":         nixosActionSaveGUI(false),
			"save-gui-rebuild": nixosActionSaveGUI(true),
			"save-file":        nixosActionSaveFile,
			"switch-gen":       nixosActionSwitchGen,
			"rollback":         nixosActionRollback,
			"gc":               nixosActionGC,
			"git-clone":        nixosActionGitClone,
			"git-pull":         nixosActionGitPull(false),
			"git-pull-rebuild": nixosActionGitPull(true),
		},
	}
}

func nixosRootPath(rel string) string {
	if root := strings.TrimSpace(os.Getenv("WEBBENCH_NIXOS_TEST_ROOT")); root != "" {
		return filepath.Join(root, strings.TrimPrefix(rel, "/"))
	}
	return rel
}

func isNixOSHost() bool {
	st, err := os.Stat(nixosRootPath("/etc/NIXOS"))
	return err == nil && st.Mode().IsRegular()
}

func defaultNixOSConfigDir() string {
	return nixosRootPath("/etc/nixos")
}

func normalizeNixOSConfigDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return defaultNixOSConfigDir()
	}
	clean := filepath.Clean(dir)
	if !filepath.IsAbs(clean) {
		return defaultNixOSConfigDir()
	}
	return clean
}

func readNixOSVersion() string {
	data, err := os.ReadFile(nixosRootPath("/etc/os-release"))
	if err != nil {
		if isNixOSHost() {
			return "NixOS (unknown version)"
		}
		return "Not NixOS"
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
		}
	}
	return "NixOS"
}

func requireNixOSOwner(w http.ResponseWriter, r *http.Request) bool {
	sess := sessionFromRequest(r)
	if sess == nil || sess.UID != strconv.Itoa(os.Geteuid()) {
		w.WriteHeader(http.StatusForbidden)
		return false
	}
	return true
}

func runNixCommand(ctx context.Context, binary string, args ...string) (string, error) {
	if _, err := exec.LookPath(binary); err != nil {
		return "", fmt.Errorf("%s not found on PATH", binary)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), fmt.Errorf("%s timed out or cancelled: %w", binary, ctx.Err())
	}
	return strings.TrimSpace(out.String()), err
}

func buildRebuildArgs(action, flake string, upgrade, impure, showTrace bool) ([]string, error) {
	switch action {
	case "switch", "boot", "test", "dry-build", "dry-activate":
	default:
		return nil, fmt.Errorf("unsupported nixos-rebuild action %q", action)
	}
	args := []string{action}
	flake = strings.TrimSpace(flake)
	if flake != "" {
		if !nixFlakeRe.MatchString(flake) || strings.HasPrefix(flake, "-") {
			return nil, errors.New("invalid flake target")
		}
		args = append(args, "--flake", flake)
	}
	if upgrade {
		args = append(args, "--upgrade")
	}
	if impure {
		args = append(args, "--impure")
	}
	if showTrace {
		args = append(args, "--show-trace")
	}
	return args, nil
}

func listNixOSGenerations(ctx context.Context) []nixosGeneration {
	if isNixOSHost() {
		if out, err := runNixCommand(ctx, "nixos-rebuild", "list-generations", "--json"); err == nil && out != "" {
			var gens []nixosGeneration
			if json.Unmarshal([]byte(out), &gens) == nil && len(gens) > 0 {
				sort.Slice(gens, func(i, j int) bool { return gens[i].Generation > gens[j].Generation })
				return gens
			}
		}
	}
	return scanProfileGenerations(nixosRootPath("/nix/var/nix/profiles"))
}

func scanProfileGenerations(profilesDir string) []nixosGeneration {
	entries, err := os.ReadDir(profilesDir)
	if err != nil {
		return nil
	}
	currentTarget, _ := os.Readlink(filepath.Join(profilesDir, "system"))
	currentNum := 0
	if m := nixGenLinkRe.FindStringSubmatch(filepath.Base(currentTarget)); len(m) == 2 {
		currentNum, _ = strconv.Atoi(m[1])
	}
	var gens []nixosGeneration
	for _, e := range entries {
		m := nixGenLinkRe.FindStringSubmatch(e.Name())
		if len(m) != 2 {
			continue
		}
		num, _ := strconv.Atoi(m[1])
		info, _ := e.Info()
		dateStr := "-"
		if info != nil {
			dateStr = info.ModTime().Format("2006-01-02 15:04:05")
		}
		ver := "-"
		if b, err := os.ReadFile(filepath.Join(profilesDir, e.Name(), "nixos-version")); err == nil {
			ver = strings.TrimSpace(string(b))
		}
		gens = append(gens, nixosGeneration{
			Generation:   num,
			Date:         dateStr,
			NixOSVersion: ver,
			KernelVersion: "-",
			Current:      num == currentNum,
		})
	}
	sort.Slice(gens, func(i, j int) bool { return gens[i].Generation > gens[j].Generation })
	return gens
}

func defaultNixOSGUIConfig() nixosGUIConfig {
	host, _ := os.Hostname()
	if host == "" {
		host = "nixos"
	}
	return nixosGUIConfig{
		Hostname:       host,
		Timezone:       "UTC",
		Locale:         "en_US.UTF-8",
		StateVersion:   "24.11",
		Bootloader:     "systemd-boot",
		NetworkManager: true,
		OpenSSH:        true,
		Firewall:       true,
		Flakes:         true,
		Packages:       []string{"vim", "git", "curl", "htop"},
	}
}

func parseNixOSGUIConfig(cfgDir string) nixosGUIConfig {
	cfg := defaultNixOSGUIConfig()
	for _, name := range []string{"configuration.nix", "webbench.nix"} {
		data, err := os.ReadFile(filepath.Join(cfgDir, name))
		if err != nil {
			continue
		}
		src := string(data)
		if m := nixHostNameRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.Hostname = m[1]
		}
		if m := nixTimeZoneRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.Timezone = m[1]
		}
		if m := nixLocaleRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.Locale = m[1]
		}
		if m := nixStateVerRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.StateVersion = m[1]
		}
		if m := nixSystemdBootR.FindStringSubmatch(src); len(m) == 2 && m[1] == "true" {
			cfg.Bootloader = "systemd-boot"
		} else if m := nixGrubRe.FindStringSubmatch(src); len(m) == 2 && m[1] == "true" {
			cfg.Bootloader = "grub"
		}
		if m := nixNetMgrRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.NetworkManager = m[1] == "true"
		}
		if m := nixOpenSSHRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.OpenSSH = m[1] == "true"
		}
		if m := nixFirewallRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.Firewall = m[1] == "true"
		}
		if m := nixDockerRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.Docker = m[1] == "true"
		}
		if m := nixPipewireRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.PipeWire = m[1] == "true"
		}
		if m := nixUnfreeRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.AllowUnfree = m[1] == "true"
		}
		if m := nixAutoUpgRe.FindStringSubmatch(src); len(m) == 2 {
			cfg.AutoUpgrade = m[1] == "true"
		}
		if nixFlakeFeatRe.MatchString(src) {
			cfg.Flakes = true
		}
		if m := nixPkgBlockRe.FindStringSubmatch(src); len(m) == 2 {
			var pkgs []string
			for _, tok := range strings.Fields(m[1]) {
				tok = strings.TrimPrefix(tok, "pkgs.")
				if strings.HasPrefix(tok, "#") {
					break
				}
				if nixPkgIdentRe.MatchString(tok) {
					pkgs = append(pkgs, tok)
				}
			}
			if len(pkgs) > 0 {
				cfg.Packages = pkgs
			}
		}
	}
	return cfg
}

func escapeNixString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, `${`, `\${`)
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

func generateNixOSConfig(cfg nixosGUIConfig, standalone bool) string {
	var b strings.Builder
	b.WriteString("# Generated by Webbench 3.1 NixOS Config GUI\n")
	b.WriteString("{ config, pkgs, ... }:\n\n{\n")
	if standalone {
		b.WriteString("  imports = [\n    ./hardware-configuration.nix\n  ];\n\n")
	}
	switch cfg.Bootloader {
	case "systemd-boot":
		b.WriteString("  boot.loader.systemd-boot.enable = true;\n")
		b.WriteString("  boot.loader.efi.canTouchEfiVariables = true;\n\n")
	case "grub":
		b.WriteString("  boot.loader.grub.enable = true;\n")
		b.WriteString("  boot.loader.grub.device = \"nodev\";\n")
		b.WriteString("  boot.loader.grub.efiSupport = true;\n\n")
	}
	if cfg.Hostname != "" {
		b.WriteString(fmt.Sprintf("  networking.hostName = \"%s\";\n", escapeNixString(cfg.Hostname)))
	}
	b.WriteString(fmt.Sprintf("  networking.networkmanager.enable = %v;\n", cfg.NetworkManager))
	b.WriteString(fmt.Sprintf("  networking.firewall.enable = %v;\n\n", cfg.Firewall))
	if cfg.Timezone != "" {
		b.WriteString(fmt.Sprintf("  time.timeZone = \"%s\";\n", escapeNixString(cfg.Timezone)))
	}
	if cfg.Locale != "" {
		b.WriteString(fmt.Sprintf("  i18n.defaultLocale = \"%s\";\n\n", escapeNixString(cfg.Locale)))
	}
	b.WriteString(fmt.Sprintf("  services.openssh.enable = %v;\n", cfg.OpenSSH))
	b.WriteString(fmt.Sprintf("  services.pipewire.enable = %v;\n", cfg.PipeWire))
	b.WriteString(fmt.Sprintf("  virtualisation.docker.enable = %v;\n\n", cfg.Docker))
	if cfg.Flakes {
		b.WriteString("  nix.settings.experimental-features = [ \"nix-command\" \"flakes\" ];\n")
	}
	b.WriteString(fmt.Sprintf("  nixpkgs.config.allowUnfree = %v;\n", cfg.AllowUnfree))
	b.WriteString(fmt.Sprintf("  system.autoUpgrade.enable = %v;\n\n", cfg.AutoUpgrade))
	b.WriteString("  environment.systemPackages = with pkgs; [\n")
	for _, pkg := range cfg.Packages {
		if nixPkgIdentRe.MatchString(pkg) {
			b.WriteString("    " + pkg + "\n")
		}
	}
	b.WriteString("  ];\n\n")
	ver := cfg.StateVersion
	if ver == "" {
		ver = "24.11"
	}
	b.WriteString(fmt.Sprintf("  system.stateVersion = \"%s\";\n", escapeNixString(ver)))
	b.WriteString("}\n")
	return b.String()
}

func validateNixFilename(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, `/\;|:`+"\x00\r\n") || name == "." || name == ".." || strings.HasPrefix(name, "-") {
		return "", errors.New("invalid filename")
	}
	if !strings.HasSuffix(name, ".nix") {
		name += ".nix"
	}
	return name, nil
}

func listNixFiles(cfgDir string) []os.DirEntry {
	entries, err := os.ReadDir(cfgDir)
	if err != nil {
		return nil
	}
	var out []os.DirEntry
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".nix") {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// ---------- Statically Linked Git Operations (go-git v5) ----------

func inspectGitRepo(dir string) nixosGitStatus {
	repo, err := gogit.PlainOpen(dir)
	if err != nil {
		return nixosGitStatus{IsRepo: false}
	}
	st := nixosGitStatus{IsRepo: true}
	if remote, err := repo.Remote("origin"); err == nil && len(remote.Config().URLs) > 0 {
		st.RemoteURL = remote.Config().URLs[0]
	}
	if wt, err := repo.Worktree(); err == nil {
		if status, err := wt.Status(); err == nil {
			st.Clean = status.IsClean()
		}
	}
	head, err := repo.Head()
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Branch = head.Name().Short()
	hash := head.Hash().String()
	if len(hash) > 8 {
		hash = hash[:8]
	}
	st.Commit = hash
	if iter, err := repo.Log(&gogit.LogOptions{From: head.Hash()}); err == nil {
		defer iter.Close()
		count := 0
		_ = iter.ForEach(func(c *object.Commit) error {
			if count >= 12 {
				return errors.New("limit")
			}
			msg := strings.SplitN(strings.TrimSpace(c.Message), "\n", 2)[0]
			if count == 0 {
				st.Message = msg
			}
			short := c.Hash.String()
			if len(short) > 8 {
				short = short[:8]
			}
			st.Commits = append(st.Commits, []string{
				short,
				c.Author.Name,
				c.Author.When.Format("2006-01-02 15:04"),
				msg,
			})
			count++
			return nil
		})
	}
	return st
}

func gitBasicAuth(token string) *githttp.BasicAuth {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	return &githttp.BasicAuth{Username: "git", Password: token}
}

func cloneNixOSGitRepo(ctx context.Context, repoURL, branch, targetDir, token string) (string, error) {
	repoURL = strings.TrimSpace(repoURL)
	if repoURL == "" {
		return "", errors.New("repository URL is required")
	}
	if entries, err := os.ReadDir(targetDir); err == nil && len(entries) > 0 {
		return "", fmt.Errorf("target directory %s is not empty; use Pull Latest or choose an empty directory", targetDir)
	}
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	opts := &gogit.CloneOptions{
		URL: repoURL,
	}
	if auth := gitBasicAuth(token); auth != nil {
		opts.Auth = auth
	}
	if br := strings.TrimSpace(branch); br != "" {
		opts.ReferenceName = plumbing.NewBranchReferenceName(br)
		opts.SingleBranch = true
	}
	repo, err := gogit.PlainCloneContext(ctx, targetDir, false, opts)
	if err != nil {
		return "", err
	}
	head, _ := repo.Head()
	if head != nil {
		return fmt.Sprintf("Cloned %s into %s (%s @ %s)", repoURL, targetDir, head.Name().Short(), head.Hash().String()[:8]), nil
	}
	return fmt.Sprintf("Cloned %s into %s", repoURL, targetDir), nil
}

func pullNixOSGitRepo(ctx context.Context, targetDir, branch, token string) (string, error) {
	repo, err := gogit.PlainOpen(targetDir)
	if err != nil {
		return "", fmt.Errorf("not a git repository: %w", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	opts := &gogit.PullOptions{
		RemoteName: "origin",
	}
	if auth := gitBasicAuth(token); auth != nil {
		opts.Auth = auth
	}
	if br := strings.TrimSpace(branch); br != "" {
		opts.ReferenceName = plumbing.NewBranchReferenceName(br)
		opts.SingleBranch = true
	}
	err = wt.PullContext(ctx, opts)
	if errors.Is(err, gogit.NoErrAlreadyUpToDate) {
		return "Repository is already up to date.", nil
	}
	if err != nil {
		return "", err
	}
	head, _ := repo.Head()
	if head != nil {
		return fmt.Sprintf("Pulled latest changes (%s @ %s)", head.Name().Short(), head.Hash().String()[:8]), nil
	}
	return "Pulled latest changes.", nil
}

// ---------- Action Handlers ----------

func nixosActionRebuild(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireNixOSOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	cfgDir := normalizeNixOSConfigDir(r.FormValue("config_dir"))
	st := nixosViewState{Tab: "overview", ConfigDir: cfgDir}
	if !isNixOSHost() {
		st.Error = "NixOS not detected (/etc/NIXOS not found). Cannot run nixos-rebuild on this host."
		return renderNixOSApp(r.Context(), st)
	}
	args, err := buildRebuildArgs(
		r.FormValue("action"),
		r.FormValue("flake"),
		r.FormValue("upgrade") == "true",
		r.FormValue("impure") == "true",
		r.FormValue("show_trace") == "true",
	)
	if err != nil {
		st.Error = err.Error()
		return renderNixOSApp(r.Context(), st)
	}
	out, err := runNixCommand(r.Context(), "nixos-rebuild", args...)
	st.Output = out
	if err != nil {
		st.Error = "nixos-rebuild failed: " + err.Error()
	} else {
		st.Notice = "nixos-rebuild " + strings.Join(args, " ") + " completed."
		wbui.SetTrigger(w, "status text: NixOS rebuild completed")
	}
	return renderNixOSApp(r.Context(), st)
}

func nixosActionSaveGUI(andRebuild bool) wbui.ActionFunc {
	return func(w http.ResponseWriter, r *http.Request) wbui.Node {
		if !requireNixOSOwner(w, r) {
			return wbui.AlertBanner("Forbidden: owner session required")
		}
		cfgDir := normalizeNixOSConfigDir(r.FormValue("config_dir"))
		targetFile, err := validateNixFilename(orDefault(r.FormValue("target_file"), "configuration.nix"))
		st := nixosViewState{Tab: "gui", ConfigDir: cfgDir, ActiveFile: targetFile}
		if err != nil {
			st.Error = err.Error()
			return renderNixOSApp(r.Context(), st)
		}
		var pkgs []string
		for _, tok := range strings.Fields(strings.ReplaceAll(r.FormValue("packages"), ",", " ")) {
			if !nixPkgIdentRe.MatchString(tok) {
				st.Error = fmt.Sprintf("invalid package name %q", tok)
				return renderNixOSApp(r.Context(), st)
			}
			pkgs = append(pkgs, tok)
		}
		cfg := nixosGUIConfig{
			Hostname:       strings.TrimSpace(r.FormValue("hostname")),
			Timezone:       strings.TrimSpace(r.FormValue("timezone")),
			Locale:         strings.TrimSpace(r.FormValue("locale")),
			StateVersion:   strings.TrimSpace(r.FormValue("state_version")),
			Bootloader:     r.FormValue("bootloader"),
			NetworkManager: r.FormValue("networkmanager") == "true",
			OpenSSH:        r.FormValue("openssh") == "true",
			Firewall:       r.FormValue("firewall") == "true",
			Docker:         r.FormValue("docker") == "true",
			PipeWire:       r.FormValue("pipewire") == "true",
			Flakes:         r.FormValue("flakes") == "true",
			AllowUnfree:    r.FormValue("allow_unfree") == "true",
			AutoUpgrade:    r.FormValue("auto_upgrade") == "true",
			Packages:       pkgs,
		}
		if err := os.MkdirAll(cfgDir, 0755); err != nil {
			st.Error = err.Error()
			return renderNixOSApp(r.Context(), st)
		}
		fullPath := filepath.Join(cfgDir, targetFile)
		rendered := generateNixOSConfig(cfg, targetFile == "configuration.nix")
		if err := writeRegularFile(fullPath, []byte(rendered)); err != nil {
			st.Error = "Failed to write " + fullPath + ": " + err.Error()
			return renderNixOSApp(r.Context(), st)
		}
		st.Notice = "Saved " + fullPath
		wbui.SetTrigger(w, "status text: Saved NixOS config "+wbui.SanitizeTriggerArg(targetFile))
		if andRebuild {
			if !isNixOSHost() {
				st.Error = "Saved config, but NixOS not detected (/etc/NIXOS not found) — skipping nixos-rebuild."
			} else {
				out, err := runNixCommand(r.Context(), "nixos-rebuild", "switch")
				st.Output = out
				if err != nil {
					st.Error = "Saved config, but nixos-rebuild switch failed: " + err.Error()
				} else {
					st.Notice = "Saved " + fullPath + " and rebuilt NixOS successfully."
				}
			}
		}
		return renderNixOSApp(r.Context(), st)
	}
}

func nixosActionSaveFile(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireNixOSOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	cfgDir := normalizeNixOSConfigDir(r.FormValue("config_dir"))
	filename, err := validateNixFilename(r.FormValue("filename"))
	st := nixosViewState{Tab: "files", ConfigDir: cfgDir, ActiveFile: filename}
	if err != nil {
		st.Error = err.Error()
		return renderNixOSApp(r.Context(), st)
	}
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		st.Error = err.Error()
		return renderNixOSApp(r.Context(), st)
	}
	fullPath := filepath.Join(cfgDir, filename)
	// Browser-native application/x-www-form-urlencoded encodes textarea line breaks as CRLF;
	// normalize to LF before writing POSIX/NixOS configuration files.
	content := strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n")
	if err := writeRegularFile(fullPath, []byte(content)); err != nil {
		st.Error = "Failed to save " + filename + ": " + err.Error()
		return renderNixOSApp(r.Context(), st)
	}
	st.Notice = "Saved " + fullPath
	wbui.SetTrigger(w, "status text: Saved "+wbui.SanitizeTriggerArg(filename))
	return renderNixOSApp(r.Context(), st)
}

func nixosActionSwitchGen(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireNixOSOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	st := nixosViewState{Tab: "generations", ConfigDir: normalizeNixOSConfigDir(r.URL.Query().Get("dir"))}
	if !isNixOSHost() {
		st.Error = "NixOS not detected (/etc/NIXOS not found)."
		return renderNixOSApp(r.Context(), st)
	}
	genNum, err := strconv.Atoi(r.URL.Query().Get("gen"))
	if err != nil || genNum <= 0 {
		st.Error = "Invalid generation number"
		return renderNixOSApp(r.Context(), st)
	}
	out1, err := runNixCommand(r.Context(), "nix-env", "-p", "/nix/var/nix/profiles/system", "--switch-generation", strconv.Itoa(genNum))
	if err != nil {
		st.Error = "Failed to switch generation: " + err.Error()
		st.Output = out1
		return renderNixOSApp(r.Context(), st)
	}
	out2, err := runNixCommand(r.Context(), "/nix/var/nix/profiles/system/bin/switch-to-configuration", "switch")
	st.Output = strings.TrimSpace(out1 + "\n" + out2)
	if err != nil {
		st.Error = "Switched profile link, but switch-to-configuration failed: " + err.Error()
	} else {
		st.Notice = fmt.Sprintf("Switched to NixOS generation #%d.", genNum)
	}
	return renderNixOSApp(r.Context(), st)
}

func nixosActionRollback(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireNixOSOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	st := nixosViewState{Tab: "generations", ConfigDir: normalizeNixOSConfigDir(r.URL.Query().Get("dir"))}
	if !isNixOSHost() {
		st.Error = "NixOS not detected (/etc/NIXOS not found)."
		return renderNixOSApp(r.Context(), st)
	}
	out, err := runNixCommand(r.Context(), "nixos-rebuild", "switch", "--rollback")
	st.Output = out
	if err != nil {
		st.Error = "Rollback failed: " + err.Error()
	} else {
		st.Notice = "Rolled back to previous NixOS generation."
	}
	return renderNixOSApp(r.Context(), st)
}

func nixosActionGC(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireNixOSOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	st := nixosViewState{Tab: "generations", ConfigDir: normalizeNixOSConfigDir(r.URL.Query().Get("dir"))}
	if !isNixOSHost() {
		st.Error = "NixOS not detected (/etc/NIXOS not found)."
		return renderNixOSApp(r.Context(), st)
	}
	out, err := runNixCommand(r.Context(), "nix-collect-garbage", "-d")
	st.Output = out
	if err != nil {
		st.Error = "Garbage collection failed: " + err.Error()
	} else {
		st.Notice = "Deleted old generations and collected garbage."
	}
	return renderNixOSApp(r.Context(), st)
}

func nixosActionGitClone(w http.ResponseWriter, r *http.Request) wbui.Node {
	if !requireNixOSOwner(w, r) {
		return wbui.AlertBanner("Forbidden: owner session required")
	}
	cfgDir := normalizeNixOSConfigDir(r.FormValue("config_dir"))
	st := nixosViewState{Tab: "git", ConfigDir: cfgDir}
	msg, err := cloneNixOSGitRepo(r.Context(), r.FormValue("repo_url"), r.FormValue("branch"), cfgDir, r.FormValue("token"))
	if err != nil {
		st.Error = "Git clone failed: " + err.Error()
	} else {
		st.Notice = msg
		wbui.SetTrigger(w, "status text: Cloned NixOS Git repository")
	}
	return renderNixOSApp(r.Context(), st)
}

func nixosActionGitPull(andRebuild bool) wbui.ActionFunc {
	return func(w http.ResponseWriter, r *http.Request) wbui.Node {
		if !requireNixOSOwner(w, r) {
			return wbui.AlertBanner("Forbidden: owner session required")
		}
		cfgDir := normalizeNixOSConfigDir(r.FormValue("config_dir"))
		st := nixosViewState{Tab: "git", ConfigDir: cfgDir}
		msg, err := pullNixOSGitRepo(r.Context(), cfgDir, r.FormValue("branch"), r.FormValue("token"))
		if err != nil {
			st.Error = "Git pull failed: " + err.Error()
			return renderNixOSApp(r.Context(), st)
		}
		st.Notice = msg
		if andRebuild {
			if !isNixOSHost() {
				st.Error = msg + " (NixOS not detected — skipped nixos-rebuild.)"
			} else {
				args := []string{"switch"}
				if fileExists(filepath.Join(cfgDir, "flake.nix")) {
					args = append(args, "--flake", cfgDir)
				}
				out, err := runNixCommand(r.Context(), "nixos-rebuild", args...)
				st.Output = out
				if err != nil {
					st.Error = "Pulled repo, but nixos-rebuild failed: " + err.Error()
				} else {
					st.Notice = msg + " Rebuilt NixOS successfully."
				}
			}
		}
		return renderNixOSApp(r.Context(), st)
	}
}

// ---------- UI Rendering (pkg/wbui — AmigaOS 3.1 Consistent) ----------

func nixosViewURL(tab, cfgDir, file string) string {
	q := url.Values{}
	if tab != "" {
		q.Set("tab", tab)
	}
	if cfgDir != "" {
		q.Set("dir", cfgDir)
	}
	if file != "" {
		q.Set("file", file)
	}
	return "/api/apps/nixos/view?" + q.Encode()
}

func renderNixOSApp(ctx context.Context, st nixosViewState) wbui.Node {
	cfgDir := normalizeNixOSConfigDir(st.ConfigDir)
	onNixOS := isNixOSHost()
	gens := listNixOSGenerations(ctx)
	gitInfo := inspectGitRepo(cfgDir)
	guiCfg := parseNixOSGUIConfig(cfgDir)
	nixFiles := listNixFiles(cfgDir)

	var topParts []wbui.Node
	if !onNixOS {
		topParts = append(topParts, wbui.AlertBanner("NixOS not detected (/etc/NIXOS missing). System rebuild & generation switching require NixOS; GUI config editor & embedded Git remain available."))
	}
	if st.Error != "" {
		topParts = append(topParts, wbui.AlertBanner(st.Error))
	} else if st.Notice != "" {
		topParts = append(topParts, wbui.Readout(st.Notice, true))
	}

	// --- Tab 1: Overview & Rebuild ---
	hostState := "Not NixOS (Preview Mode)"
	if onNixOS {
		hostState = "Active (/etc/NIXOS detected)"
	}
	curGen := "None detected"
	for _, g := range gens {
		if g.Current {
			curGen = fmt.Sprintf("#%d (%s)", g.Generation, g.Date)
			break
		}
	}
	cfgMode := "No configuration.nix or flake.nix found"
	hasFlake := fileExists(filepath.Join(cfgDir, "flake.nix"))
	hasClassic := fileExists(filepath.Join(cfgDir, "configuration.nix"))
	switch {
	case hasFlake && hasClassic:
		cfgMode = "flake.nix + configuration.nix"
	case hasFlake:
		cfgMode = "Flake (flake.nix)"
	case hasClassic:
		cfgMode = "Classic (configuration.nix)"
	}
	defaultFlake := ""
	if hasFlake {
		defaultFlake = cfgDir
	}

	overviewParts := []wbui.Node{
		wbui.BevelBox("NixOS Host Status",
			wbui.Field("NixOS Host", wbui.Readout(hostState, true)),
			wbui.Field("OS Release", wbui.Readout(readNixOSVersion(), true)),
			wbui.Field("Current Gen", wbui.Readout(curGen, true)),
			wbui.Field("Config Mode", wbui.Readout(cfgDir+" — "+cfgMode, true)),
			wbui.Field("Git Engine", wbui.Readout("go-git v5 (statically linked)", true)),
		),
		wbui.Form("nixos-rebuild-form",
			wbui.BevelBox("System Rebuild (nixos-rebuild)",
				wbui.Field("Config Dir", wbui.StringInput("nx-cfgdir", "config_dir", cfgDir, "/etc/nixos")),
				wbui.Field("Rebuild Action", wbui.Cycle("nx-action", "action", []string{"switch", "boot", "test", "dry-build", "dry-activate"}, "switch")),
				wbui.Field("Flake Target", wbui.StringInput("nx-flake", "flake", defaultFlake, "Optional: /etc/nixos#hostname")),
				wbui.HBox(
					wbui.Checkbox("nx-upg", "upgrade", "--upgrade", false),
					wbui.Checkbox("nx-imp", "impure", "--impure", false),
					wbui.Checkbox("nx-trc", "show_trace", "--show-trace", true),
				),
			),
			wbui.HBox(
				wbui.Button("Run nixos-rebuild", wbui.Confirm(nixosReceiver, "Run nixos-rebuild with the selected options?", wbui.Submit(nixosReceiver, "nixos-rebuild-form", "/api/apps/nixos/rebuild"))),
				wbui.Button("Refresh", wbui.GetApply(nixosReceiver, nixosViewURL("overview", cfgDir, ""), "inner")),
			),
		),
	}
	if st.Output != "" {
		overviewParts = append(overviewParts, wbui.BevelBox("Command Output",
			wbui.Raw(`<pre class="wb-doc-view wb-unpacker-output">`+htmlEscape(st.Output)+`</pre>`),
		))
	}

	// --- Tab 2: GUI Configuration Builder ---
	targetDefault := "configuration.nix"
	if hasClassic && fileExists(filepath.Join(cfgDir, "webbench.nix")) {
		targetDefault = "webbench.nix"
	}
	guiTab := wbui.Form("nixos-gui-form",
		wbui.BevelBox("System Identity & Boot",
			wbui.Field("Config Dir", wbui.StringInput("nxg-dir", "config_dir", cfgDir, "/etc/nixos")),
			wbui.Field("Target File", wbui.Cycle("nxg-target", "target_file", []string{"configuration.nix", "webbench.nix"}, targetDefault)),
			wbui.Grid2(
				wbui.Field("Hostname", wbui.StringInput("nxg-host", "hostname", guiCfg.Hostname, "nixos")),
				wbui.Field("Time Zone", wbui.StringInput("nxg-tz", "timezone", guiCfg.Timezone, "UTC")),
				wbui.Field("Locale", wbui.StringInput("nxg-loc", "locale", guiCfg.Locale, "en_US.UTF-8")),
				wbui.Field("State Version", wbui.StringInput("nxg-ver", "state_version", guiCfg.StateVersion, "24.11")),
			),
			wbui.Field("Bootloader", wbui.Cycle("nxg-boot", "bootloader", []string{"systemd-boot", "grub", "none"}, guiCfg.Bootloader)),
		),
		wbui.Grid2(
			wbui.BevelBox("Services & Networking",
				wbui.Checkbox("nxg-nm", "networkmanager", "NetworkManager", guiCfg.NetworkManager),
				wbui.Checkbox("nxg-ssh", "openssh", "OpenSSH Server", guiCfg.OpenSSH),
				wbui.Checkbox("nxg-fw", "firewall", "Firewall", guiCfg.Firewall),
				wbui.Checkbox("nxg-dkr", "docker", "Docker Daemon", guiCfg.Docker),
			),
			wbui.BevelBox("Nix & System Options",
				wbui.Checkbox("nxg-flk", "flakes", "Enable Flakes & nix-command", guiCfg.Flakes),
				wbui.Checkbox("nxg-unf", "allow_unfree", "Allow Unfree Packages", guiCfg.AllowUnfree),
				wbui.Checkbox("nxg-upg", "auto_upgrade", "System Auto-Upgrade", guiCfg.AutoUpgrade),
				wbui.Checkbox("nxg-pw", "pipewire", "PipeWire Audio", guiCfg.PipeWire),
			),
		),
		wbui.BevelBox("System Packages (environment.systemPackages)",
			wbui.Field("Packages", wbui.StringInput("nxg-pkgs", "packages", strings.Join(guiCfg.Packages, " "), "vim git curl htop")),
		),
		wbui.HBox(
			wbui.Button("Save Config", wbui.Confirm(nixosReceiver, "Write NixOS configuration file to disk?", wbui.Submit(nixosReceiver, "nixos-gui-form", "/api/apps/nixos/save-gui"))),
			wbui.Button("Save & Rebuild", wbui.Confirm(nixosReceiver, "Write NixOS configuration and run nixos-rebuild switch?", wbui.Submit(nixosReceiver, "nixos-gui-form", "/api/apps/nixos/save-gui-rebuild"))),
		),
	)

	// --- Tab 3: Nix Files (Raw Editor) ---
	activeFile := st.ActiveFile
	if activeFile == "" {
		if hasClassic {
			activeFile = "configuration.nix"
		} else if len(nixFiles) > 0 {
			activeFile = nixFiles[0].Name()
		} else {
			activeFile = "configuration.nix"
		}
	}
	fileContent := ""
	if cleanName, err := validateNixFilename(activeFile); err == nil {
		activeFile = cleanName
		if b, err := os.ReadFile(filepath.Join(cfgDir, activeFile)); err == nil {
			fileContent = string(b)
		}
	}
	var fileRows [][]wbui.Node
	for _, e := range nixFiles {
		info, _ := e.Info()
		sz, mod := "-", "-"
		if info != nil {
			sz = formatBytesShort(info.Size())
			mod = info.ModTime().Format("2006-01-02 15:04")
		}
		fileRows = append(fileRows, []wbui.Node{
			wbui.Text(e.Name()),
			wbui.Text(sz),
			wbui.Text(mod),
			wbui.Button("Edit", wbui.GetApply(nixosReceiver, nixosViewURL("files", cfgDir, e.Name()), "inner")),
		})
	}
	var fileListNode wbui.Node = wbui.Readout("No .nix files found in "+cfgDir, true)
	if len(fileRows) > 0 {
		fileListNode = wbui.ListviewNodes([]string{"File", "Size", "Modified", "Action"}, fileRows)
	}
	filesTab := wbui.VBox(
		wbui.BevelBox("Nix Files in "+cfgDir, fileListNode),
		wbui.Form("nixos-file-form",
			wbui.Raw(fmt.Sprintf(`<input type="hidden" name="config_dir" value="%s">`, htmlEscape(cfgDir))),
			wbui.BevelBox("Edit or Create .nix File",
				wbui.Field("File Name", wbui.StringInput("nxf-name", "filename", activeFile, "configuration.nix")),
				wbui.Raw(fmt.Sprintf(`<textarea class="wb-doc-edit wb-nix-editor" name="content" spellcheck="false">%s</textarea>`, htmlEscape(fileContent))),
			),
			wbui.HBox(
				wbui.SubmitButton("Save File", nixosReceiver, "nixos-file-form", "/api/apps/nixos/save-file"),
			),
		),
	)

	// --- Tab 4: Generations ---
	var genRows [][]wbui.Node
	for _, g := range gens {
		curMark := ""
		var act wbui.Node
		if g.Current {
			curMark = "Active"
			act = wbui.Text("Current")
		} else {
			urlStr := fmt.Sprintf("/api/apps/nixos/switch-gen?gen=%d&dir=%s", g.Generation, url.QueryEscape(cfgDir))
			act = wbui.Button("Switch", wbui.Confirm(nixosReceiver, fmt.Sprintf("Switch NixOS to generation #%d?", g.Generation), wbui.Send(nixosReceiver, "post: "+urlStr+" apply: inner")))
		}
		genRows = append(genRows, []wbui.Node{
			wbui.Text(strconv.Itoa(g.Generation)),
			wbui.Text(g.Date),
			wbui.Text(orDefault(g.NixOSVersion, "-")),
			wbui.Text(orDefault(g.KernelVersion, "-")),
			wbui.Text(curMark),
			act,
		})
	}
	var genListNode wbui.Node = wbui.Readout("No NixOS system generations found.", true)
	if len(genRows) > 0 {
		genListNode = wbui.ListviewNodes([]string{"Gen", "Date", "NixOS Version", "Kernel", "Status", "Action"}, genRows)
	}
	genParts := []wbui.Node{
		wbui.BevelBox(fmt.Sprintf("System Generations (%d)", len(gens)), genListNode),
		wbui.HBox(
			wbui.Button("Refresh Generations", wbui.GetApply(nixosReceiver, nixosViewURL("generations", cfgDir, ""), "inner")),
			wbui.Button("Rollback Previous", wbui.Confirm(nixosReceiver, "Roll back to the previous NixOS generation?", wbui.Send(nixosReceiver, "post: /api/apps/nixos/rollback?dir="+url.QueryEscape(cfgDir)+" apply: inner"))),
			wbui.Button("Collect Garbage", wbui.Confirm(nixosReceiver, "Delete old NixOS generations and run nix-collect-garbage -d?", wbui.Send(nixosReceiver, "post: /api/apps/nixos/gc?dir="+url.QueryEscape(cfgDir)+" apply: inner"))),
		),
	}
	if st.Output != "" && st.Tab == "generations" {
		genParts = append(genParts, wbui.BevelBox("Command Output",
			wbui.Raw(`<pre class="wb-doc-view wb-unpacker-output">`+htmlEscape(st.Output)+`</pre>`),
		))
	}

	// --- Tab 5: Git Config Repo (Embedded go-git) ---
	repoState := "Not a Git repository"
	if gitInfo.IsRepo {
		cleanStr := "modified"
		if gitInfo.Clean {
			cleanStr = "clean"
		}
		repoState = fmt.Sprintf("Branch %s @ %s (%s)", orDefault(gitInfo.Branch, "HEAD"), orDefault(gitInfo.Commit, "-"), cleanStr)
	}
	gitParts := []wbui.Node{
		wbui.BevelBox("Repository Status (Embedded go-git)",
			wbui.Field("Status", wbui.Readout(repoState, true)),
			wbui.Field("Remote Origin", wbui.Readout(orDefault(gitInfo.RemoteURL, "-"), true)),
			wbui.Field("Latest Commit", wbui.Readout(orDefault(gitInfo.Message, "-"), true)),
		),
		wbui.Form("nixos-git-form",
			wbui.BevelBox("Clone or Pull NixOS Config Repository",
				wbui.Field("Repository URL", wbui.StringInput("nxgit-url", "repo_url", gitInfo.RemoteURL, "https://github.com/user/nixos-config.git")),
				wbui.Field("Branch", wbui.StringInput("nxgit-br", "branch", gitInfo.Branch, "Optional (default branch)")),
				wbui.Field("Target Dir", wbui.StringInput("nxgit-dir", "config_dir", cfgDir, "/etc/nixos")),
				wbui.Field("HTTPS Token", wbui.Raw(`<div class="wb-string-wrap"><input class="wb-string" id="nxgit-tok" name="token" type="password" placeholder="Optional personal access token" autocomplete="off"></div>`)),
			),
			wbui.HBox(
				wbui.Button("Clone Repo", wbui.Confirm(nixosReceiver, "Clone Git repository into target directory?", wbui.Submit(nixosReceiver, "nixos-git-form", "/api/apps/nixos/git-clone"))),
				wbui.SubmitButton("Pull Latest", nixosReceiver, "nixos-git-form", "/api/apps/nixos/git-pull"),
				wbui.Button("Pull & Rebuild", wbui.Confirm(nixosReceiver, "Pull latest commits and run nixos-rebuild switch?", wbui.Submit(nixosReceiver, "nixos-git-form", "/api/apps/nixos/git-pull-rebuild"))),
			),
		),
	}
	if len(gitInfo.Commits) > 0 {
		gitParts = append(gitParts, wbui.BevelBox("Recent Commits",
			wbui.Listview([]string{"Commit", "Author", "Date", "Message"}, gitInfo.Commits),
		))
	}
	if st.Output != "" && st.Tab == "git" {
		gitParts = append(gitParts, wbui.BevelBox("Rebuild Output",
			wbui.Raw(`<pre class="wb-doc-view wb-unpacker-output">`+htmlEscape(st.Output)+`</pre>`),
		))
	}

	tabs := wbui.TabsActive("nixos-tabs", st.Tab,
		wbui.Tab{Key: "overview", Label: "Overview & Rebuild", Content: wbui.VBox(overviewParts...)},
		wbui.Tab{Key: "gui", Label: "GUI Config", Content: guiTab},
		wbui.Tab{Key: "files", Label: "Nix Files", Content: filesTab},
		wbui.Tab{Key: "generations", Label: fmt.Sprintf("Generations (%d)", len(gens)), Content: wbui.VBox(genParts...)},
		wbui.Tab{Key: "git", Label: "Git Repo", Content: wbui.VBox(gitParts...)},
	)

	topParts = append(topParts, tabs)
	return wbui.VBox(topParts...)
}
