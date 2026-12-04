package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const cftManifestURL = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json"

var chromiumProvisionMu sync.Mutex

type chromiumProvisionState struct {
	Active     bool   `json:"active"`
	Phase      string `json:"phase"`
	Version    string `json:"version"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Percent    int    `json:"percent"`
	Message    string `json:"message"`
	Error      string `json:"error,omitempty"`
}

var (
	provisionStateMu sync.RWMutex
	provisionState   chromiumProvisionState
)

func setChromiumProvisionState(fn func(*chromiumProvisionState)) {
	provisionStateMu.Lock()
	fn(&provisionState)
	provisionStateMu.Unlock()
}

func getChromiumProvisionState() chromiumProvisionState {
	provisionStateMu.RLock()
	defer provisionStateMu.RUnlock()
	return provisionState
}

type progressReader struct {
	r       io.Reader
	onBytes func(n int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 && p.onBytes != nil {
		p.onBytes(int64(n))
	}
	return n, err
}

type cftManifest struct {
	Channels struct {
		Stable struct {
			Version   string `json:"version"`
			Downloads struct {
				HeadlessShell []struct {
					Platform string `json:"platform"`
					URL      string `json:"url"`
				} `json:"chrome-headless-shell"`
			} `json:"downloads"`
		} `json:"Stable"`
	} `json:"channels"`
}

func cftPlatformKey(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "linux/amd64":
		return "linux64", nil
	case "darwin/arm64":
		return "mac-arm64", nil
	case "darwin/amd64":
		return "mac-x64", nil
	default:
		return "", fmt.Errorf("portable Chrome-for-Testing is not published for %s/%s (install system chromium instead)", goos, goarch)
	}
}

func portableChromiumDir(root string) string {
	return filepath.Join(root, "browser", "runtime", runtime.GOOS+"-"+runtime.GOARCH)
}

func findPortableChromium(root string) string {
	dir := portableChromiumDir(root)
	var found string
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		base := d.Name()
		if base == "chrome-headless-shell" || base == "chromium" || base == "chrome" {
			if info, err := d.Info(); err == nil && info.Mode()&0111 != 0 {
				found = path
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found
}

func resolveCFTDownloadURL(manifestJSON []byte, goos, goarch string) (version, downloadURL string, err error) {
	plat, err := cftPlatformKey(goos, goarch)
	if err != nil {
		return "", "", err
	}
	var m cftManifest
	if err := json.Unmarshal(manifestJSON, &m); err != nil {
		return "", "", fmt.Errorf("failed to parse Chrome-for-Testing manifest: %w", err)
	}
	for _, item := range m.Channels.Stable.Downloads.HeadlessShell {
		if item.Platform == plat && strings.HasPrefix(item.URL, "https://") {
			return m.Channels.Stable.Version, item.URL, nil
		}
	}
	return "", "", fmt.Errorf("no chrome-headless-shell download found for %s", plat)
}

func extractChromiumZip(zipPath, destDir string) error {
	return extractChromiumZipProgress(zipPath, destDir, nil)
}

func extractChromiumZipProgress(zipPath, destDir string, onFile func(done, total int)) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if err := os.MkdirAll(destDir, 0755); err != nil {
		return err
	}
	const maxTotalBytes = 512 << 20
	var written int64
	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)
	totalFiles := len(zr.File)

	for idx, f := range zr.File {
		if onFile != nil {
			onFile(idx+1, totalFiles)
		}
		name := filepath.Clean(f.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("unsafe zip entry %q", f.Name)
		}
		target := filepath.Join(destDir, name)
		if !strings.HasPrefix(target, cleanDest) {
			return fmt.Errorf("zip path escape %q", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if f.Mode()&os.ModeSymlink != 0 {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			linkBytes, err := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(string(linkBytes), target); err != nil {
				return err
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0644
		}
		if filepath.Base(target) == "chrome-headless-shell" {
			mode |= 0755
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, maxTotalBytes-written+1))
		closeErr := out.Close()
		_ = rc.Close()
		written += n
		if written > maxTotalBytes {
			return errors.New("downloaded archive exceeds 512 MiB limit")
		}
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
	}
	return nil
}

func provisionPortableChromium(ctx context.Context, root, manifestURL string) (string, string, error) {
	chromiumProvisionMu.Lock()
	defer chromiumProvisionMu.Unlock()

	if existing := findPortableChromium(root); existing != "" {
		setChromiumProvisionState(func(s *chromiumProvisionState) {
			*s = chromiumProvisionState{Active: false, Phase: "done", Version: "cached", Percent: 100, Message: "Portable Chromium ready (100%)"}
		})
		return existing, "cached", nil
	}
	fail := func(err error) (string, string, error) {
		setChromiumProvisionState(func(s *chromiumProvisionState) {
			s.Active = false
			s.Phase = "error"
			s.Error = err.Error()
			s.Message = err.Error()
		})
		return "", "", err
	}

	setChromiumProvisionState(func(s *chromiumProvisionState) {
		*s = chromiumProvisionState{Active: true, Phase: "manifest", Percent: 2, Message: "Fetching Chrome-for-Testing manifest..."}
	})
	if manifestURL == "" {
		manifestURL = cftManifestURL
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return fail(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fail(fmt.Errorf("failed to fetch Chrome-for-Testing manifest: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("manifest request returned HTTP %d", resp.StatusCode))
	}
	manifestBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fail(err)
	}
	ver, dlURL, err := resolveCFTDownloadURL(manifestBytes, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return fail(err)
	}

	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return fail(err)
	}
	dlResp, err := client.Do(dlReq)
	if err != nil {
		return fail(fmt.Errorf("failed to download Chromium %s: %w", ver, err))
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("download returned HTTP %d", dlResp.StatusCode))
	}

	totalBytes := dlResp.ContentLength
	setChromiumProvisionState(func(s *chromiumProvisionState) {
		s.Phase = "downloading"
		s.Version = ver
		s.Total = totalBytes
		s.Percent = 5
		s.Message = fmt.Sprintf("Downloading Chromium %s...", ver)
	})

	tmpZip, err := os.CreateTemp("", "webbench-cft-*.zip")
	if err != nil {
		return fail(err)
	}
	tmpZipPath := tmpZip.Name()
	defer os.Remove(tmpZipPath)

	var gotBytes int64
	pr := &progressReader{
		r: io.LimitReader(dlResp.Body, 400<<20),
		onBytes: func(n int64) {
			gotBytes += n
			pct := 10
			msg := fmt.Sprintf("Downloading Chromium %s: %s", ver, formatBytesShort(gotBytes))
			if totalBytes > 0 {
				pct = 5 + int((gotBytes*80)/totalBytes)
				if pct > 85 {
					pct = 85
				}
				msg = fmt.Sprintf("Downloading %s: %d%% (%s / %s)", ver, pct, formatBytesShort(gotBytes), formatBytesShort(totalBytes))
			}
			setChromiumProvisionState(func(s *chromiumProvisionState) {
				s.Downloaded = gotBytes
				s.Percent = pct
				s.Message = msg
			})
		},
	}

	if _, err := io.Copy(tmpZip, pr); err != nil {
		_ = tmpZip.Close()
		return fail(err)
	}
	if err := tmpZip.Close(); err != nil {
		return fail(err)
	}

	setChromiumProvisionState(func(s *chromiumProvisionState) {
		s.Phase = "extracting"
		s.Percent = 86
		s.Message = fmt.Sprintf("Extracting Chromium %s...", ver)
	})

	destDir := portableChromiumDir(root)
	tmpExtract := destDir + ".tmp"
	_ = os.RemoveAll(tmpExtract)
	if err := extractChromiumZipProgress(tmpZipPath, tmpExtract, func(done, total int) {
		if total > 0 {
			pct := 86 + (done*13)/total
			setChromiumProvisionState(func(s *chromiumProvisionState) {
				s.Percent = min(99, pct)
				s.Message = fmt.Sprintf("Extracting Chromium %s: %d/%d files", ver, done, total)
			})
		}
	}); err != nil {
		_ = os.RemoveAll(tmpExtract)
		return fail(err)
	}
	_ = os.RemoveAll(destDir)
	if err := os.MkdirAll(filepath.Dir(destDir), 0755); err != nil {
		_ = os.RemoveAll(tmpExtract)
		return fail(err)
	}
	if err := os.Rename(tmpExtract, destDir); err != nil {
		_ = os.RemoveAll(tmpExtract)
		return fail(err)
	}
	bin := findPortableChromium(root)
	if bin == "" {
		return fail(errors.New("extracted archive did not contain chrome-headless-shell executable"))
	}
	setChromiumProvisionState(func(s *chromiumProvisionState) {
		s.Active = false
		s.Phase = "done"
		s.Percent = 100
		s.Message = fmt.Sprintf("Chromium %s ready (100%%)", ver)
	})
	return bin, ver, nil
}
