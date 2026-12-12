package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const cftLastKnownGoodURL = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json"

type chromiumPaths struct {
	Root       string
	RuntimeDir string
	ConfigDir  string
	DataDir    string
	ProfileDir string
	StateFile  string
	CacheDir   string
}

func resolveChromiumPaths(root string) chromiumPaths {
	base := filepath.Join(root, "chromium")
	return chromiumPaths{
		Root:       base,
		RuntimeDir: filepath.Join(base, "runtime"),
		ConfigDir:  filepath.Join(base, "config"),
		DataDir:    filepath.Join(base, "data"),
		ProfileDir: filepath.Join(base, "data", "profile"),
		StateFile:  filepath.Join(base, "data", "state.json"),
		CacheDir:   filepath.Join(base, "cache"),
	}
}

func ensureChromiumDirs(root string) (chromiumPaths, error) {
	p := resolveChromiumPaths(root)
	for _, d := range []string{p.Root, p.RuntimeDir, p.ConfigDir, p.DataDir, p.ProfileDir, p.CacheDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return p, err
		}
	}
	return p, nil
}

func cftPlatformForHost() (string, error) {
	switch runtime.GOOS {
	case "linux":
		if runtime.GOARCH == "amd64" {
			return "linux64", nil
		}
		return "", fmt.Errorf("Chrome for Testing has no official %s/%s binary; install system chromium via your package manager", runtime.GOOS, runtime.GOARCH)
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "mac-arm64", nil
		}
		if runtime.GOARCH == "amd64" {
			return "mac-x64", nil
		}
	}
	return "", fmt.Errorf("unsupported platform %s/%s for portable Chromium provisioning", runtime.GOOS, runtime.GOARCH)
}

func findProvisionedChromium(runtimeDir string) string {
	candidates := []string{
		filepath.Join(runtimeDir, "chrome-headless-shell-linux64", "chrome-headless-shell"),
		filepath.Join(runtimeDir, "chrome-linux64", "chrome"),
		filepath.Join(runtimeDir, "chrome-headless-shell-mac-arm64", "chrome-headless-shell"),
		filepath.Join(runtimeDir, "chrome-headless-shell-mac-x64", "chrome-headless-shell"),
		filepath.Join(runtimeDir, "chrome-mac-arm64", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"),
		filepath.Join(runtimeDir, "chrome-mac-x64", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"),
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// findChromiumBinary prefers system Chromium/Chrome (which has its OS shared libraries installed)
// and falls back to the portable Chrome-for-Testing runtime in ./chromium/runtime/.
func findChromiumBinary(root string) string {
	if envBin := strings.TrimSpace(os.Getenv("WEBBENCH_CHROMIUM")); envBin != "" {
		if st, err := os.Stat(envBin); err == nil && !st.IsDir() {
			return envBin
		}
	}
	names := []string{
		"chromium",
		"chromium-browser",
		"google-chrome",
		"google-chrome-stable",
		"brave-browser",
	}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			return p
		}
	}
	absCandidates := []string{
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/google-chrome",
		"/usr/bin/google-chrome-stable",
		"/snap/bin/chromium",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
	}
	for _, c := range absCandidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	p := resolveChromiumPaths(root)
	return findProvisionedChromium(p.RuntimeDir)
}

type cftManifest struct {
	Channels struct {
		Stable struct {
			Version   string `json:"version"`
			Downloads map[string][]struct {
				Platform string `json:"platform"`
				URL      string `json:"url"`
			} `json:"downloads"`
		} `json:"Stable"`
	} `json:"channels"`
}

func parseCFTDownloadURL(manifestJSON []byte, platform string) (version string, downloadURL string, err error) {
	var m cftManifest
	if err := json.Unmarshal(manifestJSON, &m); err != nil {
		return "", "", fmt.Errorf("parse Chrome for Testing manifest: %w", err)
	}
	version = m.Channels.Stable.Version
	for _, key := range []string{"chrome-headless-shell", "chrome"} {
		for _, item := range m.Channels.Stable.Downloads[key] {
			if item.Platform == platform && strings.HasPrefix(item.URL, "https://") {
				return version, item.URL, nil
			}
		}
	}
	return "", "", fmt.Errorf("no Chrome for Testing download found for platform %q", platform)
}

type chromiumProvisionState struct {
	Running bool   `json:"running"`
	Done    bool   `json:"done"`
	Percent int    `json:"percent"`
	Stage   string `json:"stage"`
	Error   string `json:"error,omitempty"`
	Binary  string `json:"binary,omitempty"`
	Version string `json:"version,omitempty"`
}

var (
	chrProvMu    sync.Mutex
	chrProvState chromiumProvisionState
)

func getChromiumProvisionState() chromiumProvisionState {
	chrProvMu.Lock()
	defer chrProvMu.Unlock()
	return chrProvState
}

func setChromiumProvisionState(fn func(*chromiumProvisionState)) {
	chrProvMu.Lock()
	fn(&chrProvState)
	chrProvMu.Unlock()
}

func startChromiumProvisionAsync(root string) chromiumProvisionState {
	chrProvMu.Lock()
	if chrProvState.Running {
		st := chrProvState
		chrProvMu.Unlock()
		return st
	}
	chrProvState = chromiumProvisionState{
		Running: true,
		Percent: 2,
		Stage:   "Fetching Chrome for Testing manifest...",
	}
	st := chrProvState
	chrProvMu.Unlock()

	go func() {
		bin, ver, err := provisionPortableChromium(root, func(pct int, stage string) {
			setChromiumProvisionState(func(s *chromiumProvisionState) {
				s.Percent = pct
				s.Stage = stage
			})
		})
		setChromiumProvisionState(func(s *chromiumProvisionState) {
			s.Running = false
			if err != nil {
				s.Error = err.Error()
				s.Stage = "Provisioning failed"
			} else {
				s.Done = true
				s.Percent = 100
				s.Binary = bin
				s.Version = ver
				s.Stage = "Ready (" + ver + ")"
			}
		})
	}()
	return st
}

func provisionPortableChromium(root string, progress func(pct int, stage string)) (string, string, error) {
	if progress == nil {
		progress = func(int, string) {}
	}
	platform, err := cftPlatformForHost()
	if err != nil {
		return "", "", err
	}
	paths, err := ensureChromiumDirs(root)
	if err != nil {
		return "", "", err
	}

	client := &http.Client{Timeout: 10 * time.Minute}
	progress(5, "Fetching Chrome for Testing manifest...")
	resp, err := client.Get(cftLastKnownGoodURL)
	if err != nil {
		return "", "", fmt.Errorf("fetch manifest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("manifest HTTP %d", resp.StatusCode)
	}
	manifestBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return "", "", err
	}
	ver, dlURL, err := parseCFTDownloadURL(manifestBytes, platform)
	if err != nil {
		return "", "", err
	}

	progress(10, fmt.Sprintf("Downloading Chromium %s (%s)...", ver, platform))
	dlResp, err := client.Get(dlURL)
	if err != nil {
		return "", "", fmt.Errorf("download archive: %w", err)
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("download HTTP %d", dlResp.StatusCode)
	}

	tmpZip := filepath.Join(paths.CacheDir, "chromium-download.zip.tmp")
	f, err := os.OpenFile(tmpZip, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", "", err
	}
	total := dlResp.ContentLength
	var written int64
	buf := make([]byte, 64*1024)
	lastPct := 10
	for {
		n, rerr := dlResp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				_ = os.Remove(tmpZip)
				return "", "", werr
			}
			written += int64(n)
			if total > 0 {
				pct := 10 + int((written*65)/total)
				if pct > 75 {
					pct = 75
				}
				if pct != lastPct {
					lastPct = pct
					progress(pct, fmt.Sprintf("Downloading %s (%d/%d MB)...", ver, written/(1024*1024), total/(1024*1024)))
				}
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = f.Close()
			_ = os.Remove(tmpZip)
			return "", "", rerr
		}
	}
	_ = f.Close()
	defer os.Remove(tmpZip)

	progress(78, "Extracting Chromium runtime into ./chromium/runtime/...")
	if err := extractZipSafe(tmpZip, paths.RuntimeDir, func(done, count int) {
		if count > 0 {
			pct := 78 + (done*20)/count
			if pct > 98 {
				pct = 98
			}
			progress(pct, fmt.Sprintf("Extracting runtime (%d/%d files)...", done, count))
		}
	}); err != nil {
		return "", "", err
	}

	bin := findProvisionedChromium(paths.RuntimeDir)
	if bin == "" {
		return "", "", errors.New("extracted archive did not contain a runnable Chromium binary")
	}
	_ = os.Chmod(bin, 0o755)
	progress(100, "Ready ("+ver+")")
	return bin, ver, nil
}

func extractZipSafe(zipPath, destDir string, progress func(done, total int)) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o700); err != nil {
		return err
	}
	realDest, err := filepath.EvalSymlinks(absDest)
	if err != nil {
		realDest = absDest
	}
	withinDest := func(p string) bool {
		return p == realDest || strings.HasPrefix(p, realDest+string(os.PathSeparator))
	}
	const maxExtractBytes int64 = 2 << 30
	var remaining int64 = maxExtractBytes

	total := len(zr.File)
	for i, zf := range zr.File {
		target := filepath.Join(realDest, filepath.Clean(zf.Name))
		if !withinDest(target) {
			return fmt.Errorf("zip entry escapes destination: %s", zf.Name)
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		parentDir := filepath.Dir(target)
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			return err
		}
		if realParent, err := filepath.EvalSymlinks(parentDir); err != nil || !withinDest(realParent) {
			return fmt.Errorf("zip parent escapes destination: %s", zf.Name)
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			linkBytes, _ := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			linkTarget := string(linkBytes)
			if filepath.IsAbs(linkTarget) {
				return fmt.Errorf("zip symlink target must be relative: %s", zf.Name)
			}
			resolved := filepath.Clean(filepath.Join(parentDir, linkTarget))
			if !withinDest(resolved) {
				return fmt.Errorf("zip symlink escapes destination: %s -> %s", zf.Name, linkTarget)
			}
			_ = os.Remove(target)
			if err := os.Symlink(linkTarget, target); err != nil {
				return err
			}
			continue
		}
		if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(target)
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		mode := zf.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		n, cerr := io.Copy(out, io.LimitReader(rc, remaining+1))
		_ = out.Close()
		_ = rc.Close()
		remaining -= n
		if remaining < 0 {
			_ = os.Remove(target)
			return errors.New("extracted archive exceeds size limit")
		}
		if cerr != nil {
			return cerr
		}
		if progress != nil && (i%25 == 0 || i == total-1) {
			progress(i+1, total)
		}
	}
	return nil
}
