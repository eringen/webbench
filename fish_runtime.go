package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type FishEnv struct {
	RootDir     string // <project>/fish
	BinDir      string // <project>/fish/.bin (fallback/Darwin local runtime cache)
	ConfigHome  string // <project>/fish/config  (XDG_CONFIG_HOME -> .../fish/config.fish)
	DataHome    string // <project>/fish/data    (XDG_DATA_HOME   -> .../fish/fish_history)
	CacheHome   string // <project>/fish/cache   (XDG_CACHE_HOME)
	ConfigFile  string // <project>/fish/config/fish/config.fish
	HistoryFile string // <project>/fish/data/fish/fish_history
	BinaryPath  string // Executable path (Linux /proc/<pid>/fd/<memfd> or <project>/fish/.bin/fish)
}

var (
	fishMu         sync.Mutex
	cachedFish     *FishEnv
	cachedFishRoot string
)

// projectFishPaths returns the project-local fish directory layout without touching
// any host directories outside projectRoot.
func projectFishPaths(projectRoot string) *FishEnv {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		absRoot = projectRoot
	}
	base := filepath.Join(absRoot, "fish")
	cfgHome := filepath.Join(base, "config")
	dataHome := filepath.Join(base, "data")
	cacheHome := filepath.Join(base, "cache")
	return &FishEnv{
		RootDir:     base,
		BinDir:      filepath.Join(base, ".bin"),
		ConfigHome:  cfgHome,
		DataHome:    dataHome,
		CacheHome:   cacheHome,
		ConfigFile:  filepath.Join(cfgHome, "fish", "config.fish"),
		HistoryFile: filepath.Join(dataHome, "fish", "fish_history"),
	}
}

// ensureProjectFishConfig creates the project-local fish config, hooks, and data/history
// directories inside <projectRoot>/fish/ so fish never uses ~/.config/fish or ~/.local/share/fish.
func ensureProjectFishConfig(fe *FishEnv) error {
	confDir := filepath.Join(fe.ConfigHome, "fish", "conf.d")
	funcDir := filepath.Join(fe.ConfigHome, "fish", "functions")
	dataDir := filepath.Join(fe.DataHome, "fish")
	cacheDir := filepath.Join(fe.CacheHome, "fish")

	for _, d := range []string{confDir, funcDir, dataDir, cacheDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return err
		}
	}

	hookScript := `# Managed by Webbench 3.1 - Embedded Fish PTY integration
function fish --description "Run embedded Webbench fish runtime"
    "$SHELL" $argv
end

function __wb_emit_prompt --on-event fish_prompt
    printf '\033]7;file://localhost%s\007\033]777;wb;fish;;%s\007' "$PWD" "$fish_pid"
end

function __wb_emit_preexec --on-event fish_preexec
    printf '\033]777;wb;fish;%s;%s\007' "$argv[1]" "$fish_pid"
end
`
	if err := os.WriteFile(filepath.Join(confDir, "webbench.fish"), []byte(hookScript), 0644); err != nil {
		return err
	}

	if !fileExists(fe.ConfigFile) {
		defaultCfg := `# Webbench 3.1 Project-Local Fish Configuration
# All config, functions, variables, and fish_history live inside ./fish/

set -g fish_greeting "Webbench 3.1 Fish Shell (embedded single-binary runtime)"

function fish_prompt
    set -l cwd (prompt_pwd)
    printf '1.%s> ' "$cwd"
end
`
		if err := os.WriteFile(fe.ConfigFile, []byte(defaultCfg), 0644); err != nil {
			return err
		}
	}

	if !fileExists(fe.HistoryFile) {
		_ = os.WriteFile(fe.HistoryFile, []byte(""), 0600)
	}
	return nil
}

// ensureLocalFish prepares the embedded fish binary and project-local config/history
// with zero network access and zero installation onto the host system.
func ensureLocalFish(projectRoot string) (*FishEnv, error) {
	fishMu.Lock()
	defer fishMu.Unlock()

	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		absRoot = projectRoot
	}

	if cachedFish != nil && cachedFishRoot == absRoot && cachedFish.BinaryPath != "" && isRunnableFish(cachedFish.BinaryPath) {
		_ = ensureProjectFishConfig(cachedFish)
		return cachedFish, nil
	}

	fe := projectFishPaths(absRoot)
	if err := ensureProjectFishConfig(fe); err != nil {
		return nil, err
	}

	binPath, err := materializeEmbeddedFish(fe)
	if err != nil {
		return nil, err
	}
	fe.BinaryPath = binPath
	cachedFish = fe
	cachedFishRoot = absRoot
	return fe, nil
}

func unpackEmbeddedFishToProject(fe *FishEnv) (string, error) {
	if len(embeddedFishGZ) == 0 {
		return "", fmt.Errorf("embedded fish payload is empty")
	}
	if err := os.MkdirAll(fe.BinDir, 0700); err != nil {
		return "", err
	}

	sum := sha256.Sum256(embeddedFishGZ)
	wantStamp := hex.EncodeToString(sum[:16])
	target := filepath.Join(fe.BinDir, "fish")
	stampFile := filepath.Join(fe.BinDir, ".sha256")

	if got, err := os.ReadFile(stampFile); err == nil && strings.TrimSpace(string(got)) == wantStamp && isRunnableFish(target) {
		return target, nil
	}

	gr, err := gzip.NewReader(bytes.NewReader(embeddedFishGZ))
	if err != nil {
		return "", err
	}
	defer gr.Close()

	tmp := target + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0700)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, gr); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	_ = os.WriteFile(stampFile, []byte(wantStamp+"\n"), 0600)
	return target, nil
}

func isRunnableFish(path string) bool {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Mode()&0111 == 0 {
		return false
	}
	out, err := exec.Command(path, "--version").CombinedOutput()
	return err == nil && strings.Contains(strings.ToLower(string(out)), "fish")
}
