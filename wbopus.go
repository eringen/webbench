package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"webbench/pkg/wbui"
)

type wbOpusEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	Perms   string `json:"perms"`
	Mode    string `json:"mode"`
	ModTime string `json:"modTime"`
	ModUnix int64  `json:"modUnix"`
}

type wbOpusDrive struct {
	Name  string `json:"name"`
	Mount string `json:"mount"`
}

type wbOpusListResponse struct {
	Path       string        `json:"path"`
	Parent     string        `json:"parent"`
	Entries    []wbOpusEntry `json:"entries"`
	Drives     []wbOpusDrive `json:"drives"`
	FreeBytes  int64         `json:"freeBytes"`
	TotalBytes int64         `json:"totalBytes"`
	DirCount   int           `json:"dirCount"`
	FileCount  int           `json:"fileCount"`
	TotalSize  int64         `json:"totalSize"`
}

func wbOpusDefaultDir() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return projectRoot
}

func wbOpusValidateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return "", fmt.Errorf("invalid name %q", name)
	}
	return name, nil
}

func wbOpusValidateAbs(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("path is required")
	}
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) {
		return "", fmt.Errorf("path must be absolute: %q", p)
	}
	return clean, nil
}

func wbOpusIsSubpath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && rel != "..")
}

func wbOpusListDir(rawPath, sortBy string, includeDots bool) (*wbOpusListResponse, error) {
	if strings.TrimSpace(rawPath) == "" {
		rawPath = wbOpusDefaultDir()
	}
	clean, err := wbOpusValidateAbs(rawPath)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(clean)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		clean = filepath.Dir(clean)
	}
	dirEntries, err := os.ReadDir(clean)
	if err != nil {
		return nil, err
	}

	entries := make([]wbOpusEntry, 0, len(dirEntries))
	var dirCount, fileCount int
	var totalSize int64

	for _, de := range dirEntries {
		name := de.Name()
		if !includeDots && strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(clean, name)
		info, err := de.Info()
		if err != nil {
			continue
		}
		isDir := de.IsDir()
		if de.Type()&os.ModeSymlink != 0 {
			if targetInfo, serr := os.Stat(full); serr == nil {
				isDir = targetInfo.IsDir()
				info = targetInfo
			}
		}
		sz := info.Size()
		if isDir {
			dirCount++
			sz = 0
		} else {
			fileCount++
			totalSize += sz
		}
		entries = append(entries, wbOpusEntry{
			Name:    name,
			Path:    full,
			IsDir:   isDir,
			Size:    sz,
			Perms:   modeToAmigaFlags(info.Mode()),
			Mode:    fmt.Sprintf("%04o", info.Mode().Perm()),
			ModTime: info.ModTime().Format("2006-01-02 15:04"),
			ModUnix: info.ModTime().Unix(),
		})
	}

	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		switch strings.ToLower(sortBy) {
		case "size":
			if a.Size != b.Size {
				return a.Size > b.Size
			}
		case "date":
			if a.ModUnix != b.ModUnix {
				return a.ModUnix > b.ModUnix
			}
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})

	parent := filepath.Dir(clean)
	if parent == clean {
		parent = ""
	}

	capK, usedK := statMountUsage(clean)
	freeBytes := max64(0, capK-usedK) * 1024
	totalBytes := capK * 1024

	drives := make([]wbOpusDrive, 0, 8)
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		drives = append(drives, wbOpusDrive{Name: "Home:", Mount: h})
	}
	for _, d := range detectSystemDrives() {
		if d.Mount != "" {
			drives = append(drives, wbOpusDrive{Name: d.Name, Mount: d.Mount})
		}
	}

	return &wbOpusListResponse{
		Path:       clean,
		Parent:     parent,
		Entries:    entries,
		Drives:     drives,
		FreeBytes:  freeBytes,
		TotalBytes: totalBytes,
		DirCount:   dirCount,
		FileCount:  fileCount,
		TotalSize:  totalSize,
	}, nil
}

func wbOpusCopyEntry(src, dst string) error {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if st.IsDir() && wbOpusIsSubpath(src, dst) {
		return fmt.Errorf("cannot copy directory %q into itself", filepath.Base(src))
	}
	if st.IsDir() {
		realSrc, err := filepath.EvalSymlinks(src)
		if err != nil {
			return err
		}
		realParent, err := filepath.EvalSymlinks(filepath.Dir(dst))
		if err != nil {
			return err
		}
		if wbOpusIsSubpath(realSrc, filepath.Join(realParent, filepath.Base(dst))) {
			return errors.New("cannot copy directory into itself through a symlink")
		}
	}
	// Copy never overwrites an existing destination, including a dangling link.
	return copyRecursive(src, dst)
}

func wbOpusMoveEntry(src, dst string) error {
	if src == dst {
		return nil
	}
	if st, err := os.Lstat(src); err == nil && st.IsDir() && wbOpusIsSubpath(src, dst) {
		return fmt.Errorf("cannot move directory %q into itself", filepath.Base(src))
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := wbOpusCopyEntry(src, dst); err != nil {
		return err
	}
	return os.RemoveAll(src)
}

func wbOpusDirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func wbOpusArchiveItems(items []string, dstArchive string) (int, error) {
	lower := strings.ToLower(dstArchive)
	if strings.HasSuffix(lower, ".zip") {
		return wbOpusCreateZip(items, dstArchive)
	}
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
		return wbOpusCreateTarGZ(items, dstArchive)
	}
	return 0, errors.New("archive name must end with .zip, .tar.gz, or .tgz")
}

// Reject archives within an input directory before creating the output. Otherwise
// walking that directory can archive the growing output into itself indefinitely.
func validateArchiveDestination(items []string, dst string) error {
	parent, err := filepath.EvalSymlinks(filepath.Dir(dst))
	if err != nil {
		return err
	}
	dst = filepath.Join(parent, filepath.Base(dst))
	for _, item := range items {
		real, err := filepath.EvalSymlinks(item)
		if err != nil {
			return err
		}
		info, err := os.Stat(real)
		if err != nil {
			return err
		}
		if real == dst || (info.IsDir() && wbOpusIsSubpath(real, dst)) {
			return errors.New("archive destination must be outside selected inputs")
		}
	}
	return nil
}

func wbOpusCreateZip(items []string, dstPath string) (int, error) {
	if err := validateArchiveDestination(items, dstPath); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	zw := zip.NewWriter(f)
	count := 0
	for _, item := range items {
		baseParent := filepath.Dir(item)
		err := filepath.Walk(item, func(path string, info os.FileInfo, werr error) error {
			if werr != nil {
				return werr
			}
			rel, err := filepath.Rel(baseParent, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if info.IsDir() {
				if rel != "." {
					_, err = zw.Create(rel + "/")
				}
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			hdr, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			hdr.Name = rel
			hdr.Method = zip.Deflate
			w, err := zw.CreateHeader(hdr)
			if err != nil {
				return err
			}
			src, err := openRegularFile(path)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(w, src)
			_ = src.Close()
			if cerr == nil {
				count++
			}
			return cerr
		})
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(dstPath)
			return 0, err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(dstPath)
		return 0, err
	}
	return count, f.Close()
}

func wbOpusCreateTarGZ(items []string, dstPath string) (int, error) {
	if err := validateArchiveDestination(items, dstPath); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	count := 0
	for _, item := range items {
		baseParent := filepath.Dir(item)
		err := filepath.Walk(item, func(path string, info os.FileInfo, werr error) error {
			if werr != nil {
				return werr
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(baseParent, path)
			if err != nil {
				return err
			}
			hdr, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = filepath.ToSlash(rel)
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			src, err := openRegularFile(path)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(tw, src)
			_ = src.Close()
			if cerr == nil {
				count++
			}
			return cerr
		})
		if err != nil {
			_ = tw.Close()
			_ = gw.Close()
			_ = f.Close()
			_ = os.Remove(dstPath)
			return 0, err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gw.Close()
		_ = f.Close()
		_ = os.Remove(dstPath)
		return 0, err
	}
	if err := gw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(dstPath)
		return 0, err
	}
	return count, f.Close()
}

func wbOpusHexPreview(path string, maxBytes int64) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", errors.New("cannot hex-read a directory")
	}
	f, err := openRegularFile(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", err
	}
	hdr := fmt.Sprintf("HexRead: %s (%d bytes total, showing %d bytes)\n\n", path, st.Size(), len(buf))
	return hdr + hex.Dump(buf), nil
}

func wbOpusParseOctalMode(raw string) (os.FileMode, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 4 {
		return 0, fmt.Errorf("invalid octal mode %q (example: 0755 or 644)", raw)
	}
	v, err := strconv.ParseUint(s, 8, 32)
	if err != nil || v > 0o7777 {
		return 0, fmt.Errorf("invalid octal mode %q (example: 0755 or 644)", raw)
	}
	return os.FileMode(v), nil
}

// ---------- WBOpus HTTP Endpoints ----------

type wbOpusOpRequest struct {
	Op     string   `json:"op"`
	SrcDir string   `json:"srcDir"`
	DstDir string   `json:"dstDir"`
	Items  []string `json:"items"`
	Arg    string   `json:"arg"`
}

type wbOpusOpResponse struct {
	Message string           `json:"message"`
	Sizes   map[string]int64 `json:"sizes,omitempty"`
	Preview string           `json:"preview,omitempty"`
}

func requireWBOpusOwner(w http.ResponseWriter, r *http.Request) bool {
	auth := sessionFromRequest(r)
	if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func executeWBOpusOp(req wbOpusOpRequest) (*wbOpusOpResponse, bool, error) {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	switch op {
	case "mkdir":
		dir, err := wbOpusValidateAbs(req.SrcDir)
		if err != nil {
			return nil, false, err
		}
		name, err := wbOpusValidateName(req.Arg)
		if err != nil {
			return nil, false, err
		}
		target := filepath.Join(dir, name)
		if err := os.Mkdir(target, 0o755); err != nil {
			return nil, false, err
		}
		return &wbOpusOpResponse{Message: "Created drawer " + name}, true, nil

	case "touch":
		dir, err := wbOpusValidateAbs(req.SrcDir)
		if err != nil {
			return nil, false, err
		}
		name, err := wbOpusValidateName(req.Arg)
		if err != nil {
			return nil, false, err
		}
		target := filepath.Join(dir, name)
		f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, false, err
		}
		_ = f.Close()
		return &wbOpusOpResponse{Message: "Created file " + name}, true, nil

	case "rename":
		if len(req.Items) != 1 {
			return nil, false, errors.New("select exactly one item to rename")
		}
		src, err := wbOpusValidateAbs(req.Items[0])
		if err != nil {
			return nil, false, err
		}
		name, err := wbOpusValidateName(req.Arg)
		if err != nil {
			return nil, false, err
		}
		dst := filepath.Join(filepath.Dir(src), name)
		if _, err := os.Lstat(dst); err == nil {
			return nil, false, fmt.Errorf("%q already exists", name)
		}
		if err := os.Rename(src, dst); err != nil {
			return nil, false, err
		}
		return &wbOpusOpResponse{Message: fmt.Sprintf("Renamed %s -> %s", filepath.Base(src), name)}, true, nil

	case "copy", "copy-as":
		if len(req.Items) == 0 {
			return nil, false, errors.New("select one or more items in Source pane")
		}
		dstDir, err := wbOpusValidateAbs(req.DstDir)
		if err != nil {
			return nil, false, err
		}
		if st, err := os.Stat(dstDir); err != nil || !st.IsDir() {
			return nil, false, errors.New("destination directory does not exist")
		}
		if op == "copy-as" {
			if len(req.Items) != 1 {
				return nil, false, errors.New("select exactly one item for Copy As")
			}
			src, err := wbOpusValidateAbs(req.Items[0])
			if err != nil {
				return nil, false, err
			}
			name, err := wbOpusValidateName(req.Arg)
			if err != nil {
				return nil, false, err
			}
			if err := wbOpusCopyEntry(src, filepath.Join(dstDir, name)); err != nil {
				return nil, false, err
			}
			return &wbOpusOpResponse{Message: fmt.Sprintf("Copied %s as %s", filepath.Base(src), name)}, true, nil
		}
		copied := 0
		for _, raw := range req.Items {
			src, err := wbOpusValidateAbs(raw)
			if err != nil {
				return nil, copied > 0, err
			}
			dst := filepath.Join(dstDir, filepath.Base(src))
			if src == dst {
				dst = filepath.Join(dstDir, "Copy_of_"+filepath.Base(src))
			}
			if err := wbOpusCopyEntry(src, dst); err != nil {
				return nil, copied > 0, err
			}
			copied++
		}
		return &wbOpusOpResponse{Message: fmt.Sprintf("Copied %d item(s) to %s", copied, dstDir)}, true, nil

	case "move":
		if len(req.Items) == 0 {
			return nil, false, errors.New("select one or more items in Source pane")
		}
		dstDir, err := wbOpusValidateAbs(req.DstDir)
		if err != nil {
			return nil, false, err
		}
		if st, err := os.Stat(dstDir); err != nil || !st.IsDir() {
			return nil, false, errors.New("destination directory does not exist")
		}
		moved := 0
		for _, raw := range req.Items {
			src, err := wbOpusValidateAbs(raw)
			if err != nil {
				return nil, moved > 0, err
			}
			dst := filepath.Join(dstDir, filepath.Base(src))
			if err := wbOpusMoveEntry(src, dst); err != nil {
				return nil, moved > 0, err
			}
			moved++
		}
		return &wbOpusOpResponse{Message: fmt.Sprintf("Moved %d item(s) to %s", moved, dstDir)}, true, nil

	case "delete":
		if len(req.Items) == 0 {
			return nil, false, errors.New("select one or more items to delete")
		}
		deleted := 0
		for _, raw := range req.Items {
			src, err := wbOpusValidateAbs(raw)
			if err != nil {
				return nil, deleted > 0, err
			}
			if src == "/" || src == string(os.PathSeparator) {
				return nil, deleted > 0, errors.New("refusing to delete root filesystem /")
			}
			if home, err := os.UserHomeDir(); err == nil && home != "" && src == filepath.Clean(home) {
				return nil, deleted > 0, errors.New("refusing to delete user home drawer")
			}
			if err := os.RemoveAll(src); err != nil {
				return nil, deleted > 0, err
			}
			deleted++
		}
		return &wbOpusOpResponse{Message: fmt.Sprintf("Deleted %d item(s)", deleted)}, true, nil

	case "chmod":
		if len(req.Items) == 0 {
			return nil, false, errors.New("select one or more items for Chmod")
		}
		mode, err := wbOpusParseOctalMode(req.Arg)
		if err != nil {
			return nil, false, err
		}
		changed := 0
		for _, raw := range req.Items {
			src, err := wbOpusValidateAbs(raw)
			if err != nil {
				return nil, changed > 0, err
			}
			if err := os.Chmod(src, mode); err != nil {
				return nil, changed > 0, err
			}
			changed++
		}
		return &wbOpusOpResponse{Message: fmt.Sprintf("Set mode %04o on %d item(s)", mode, changed)}, true, nil

	case "getsizes":
		if len(req.Items) == 0 {
			return nil, false, errors.New("select one or more drawers for GetSizes")
		}
		sizes := make(map[string]int64, len(req.Items))
		var sum int64
		for _, raw := range req.Items {
			src, err := wbOpusValidateAbs(raw)
			if err != nil {
				return nil, false, err
			}
			sz := wbOpusDirSize(src)
			sizes[src] = sz
			sum += sz
		}
		return &wbOpusOpResponse{
			Message: fmt.Sprintf("Calculated %d item(s): %s total", len(sizes), formatBytesShort(sum)),
			Sizes:   sizes,
		}, false, nil

	case "archive":
		if len(req.Items) == 0 {
			return nil, false, errors.New("select one or more items to archive")
		}
		dstDir, err := wbOpusValidateAbs(req.DstDir)
		if err != nil {
			return nil, false, err
		}
		name, err := wbOpusValidateName(req.Arg)
		if err != nil {
			return nil, false, err
		}
		cleanItems := make([]string, 0, len(req.Items))
		for _, raw := range req.Items {
			src, err := wbOpusValidateAbs(raw)
			if err != nil {
				return nil, false, err
			}
			cleanItems = append(cleanItems, src)
		}
		dstPath := filepath.Join(dstDir, name)
		n, err := wbOpusArchiveItems(cleanItems, dstPath)
		if err != nil {
			return nil, false, err
		}
		return &wbOpusOpResponse{Message: fmt.Sprintf("Archived %d file(s) into %s", n, name)}, true, nil

	case "hexread":
		if len(req.Items) != 1 {
			return nil, false, errors.New("select one file for HexRead")
		}
		src, err := wbOpusValidateAbs(req.Items[0])
		if err != nil {
			return nil, false, err
		}
		dump, err := wbOpusHexPreview(src, 16*1024)
		if err != nil {
			return nil, false, err
		}
		return &wbOpusOpResponse{Message: "HexRead " + filepath.Base(src), Preview: dump}, false, nil

	case "read":
		if len(req.Items) != 1 {
			return nil, false, errors.New("select one file to Read")
		}
		src, err := wbOpusValidateAbs(req.Items[0])
		if err != nil {
			return nil, false, err
		}
		preview, err := readFilePreview(src, 128*1024)
		if err != nil {
			return nil, false, err
		}
		return &wbOpusOpResponse{Message: "Read " + filepath.Base(src), Preview: preview}, false, nil

	default:
		return nil, false, fmt.Errorf("unknown WBOpus operation %q", req.Op)
	}
}

func mountWBOpusEndpoints(mux *http.ServeMux, fsFile string) {
	mux.HandleFunc("/api/wbopus/list", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !requireWBOpusOwner(w, r) {
			return
		}
		rawPath := r.URL.Query().Get("path")
		sortBy := r.URL.Query().Get("sort")
		dots := r.URL.Query().Get("dotfiles") == "1"
		res, err := wbOpusListDir(rawPath, sortBy, dots)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(res)
	})

	mux.HandleFunc("/api/wbopus/op", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !requireWBOpusOwner(w, r) {
			return
		}
		var req wbOpusOpRequest
		if !decodeRequestJSON(w, r, 256*1024, &req) {
			return
		}
		resp, mutated, err := executeWBOpusOp(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if mutated {
			_ = syncFilesystemMD(fsFile)
			markFingerprintCurrent()
			w.Header().Set("X-TalkDOM-Trigger", refreshTrigger)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(resp)
	})
}

// ---------- WBOpus App (Directory Opus 4 Dual-Pane File Manager) ----------

func renderWBOpusPaneHTML(side, label, initDir string) string {
	return fmt.Sprintf(
		`<section class="wb-opus-pane" data-opus-pane="%s">`+
			`<div class="wb-opus-pane-hdr" data-opus-activate="%s">`+
			`<span class="wb-opus-role" data-opus-role="%s">%s</span>`+
			`<span class="wb-opus-disk wb-grow" data-opus-disk="%s">Scanning...</span>`+
			`<button type="button" class="wb-mini-btn" data-opus-sort="%s" title="Cycle Sort">Sort: Name</button>`+
			`</div>`+
			`<div class="wb-hbox wb-opus-pathbar">`+
			`<button type="button" class="wb-mini-btn" data-opus-nav="parent" data-side="%s" title="Parent">/</button>`+
			`<button type="button" class="wb-mini-btn" data-opus-nav="home" data-side="%s" title="Home">~</button>`+
			`<button type="button" class="wb-mini-btn" data-opus-nav="root" data-side="%s" title="Root">SYS</button>`+
			`<div class="wb-string-wrap wb-grow"><input class="wb-string" data-opus-path="%s" value="%s" autocomplete="off"></div>`+
			`<button type="button" class="wb-mini-btn" data-opus-nav="go" data-side="%s">Go</button>`+
			`</div>`+
			`<div class="wb-opus-drives" data-opus-drives="%s"></div>`+
			`<div class="wb-listview wb-opus-list" data-opus-list="%s">`+
			`<table class="wb-list-table"><thead><tr><th>Name</th><th>Size</th><th>Flags</th><th>Modified</th></tr></thead>`+
			`<tbody data-opus-tbody="%s"><tr><td colspan="4">Loading...</td></tr></tbody></table>`+
			`</div>`+
			`<div class="wb-readout wb-opus-pane-stat" data-opus-stat="%s">0 dirs, 0 files</div>`+
			`</section>`,
		side, side, side, label, side, side,
		side, side, side, side, htmlEscape(initDir), side,
		side, side, side, side,
	)
}

func newWBOpusApp() *wbui.App {
	return &wbui.App{
		ID:      "wbopus",
		Name:    "WBOpus",
		Icon:    "drawer",
		Width:   1040,
		Height:  640,
		Comment: "Directory Opus-style Dual-Pane File Manager",
		Render: func(r *http.Request) wbui.Node {
			id := wbui.NextWindowID()
			leftDir := wbOpusDefaultDir()
			rightDir := projectRoot
			if rightDir == "" {
				rightDir = leftDir
			}
			if q := strings.TrimSpace(r.URL.Query().Get("dir")); q != "" {
				if clean, err := wbOpusValidateAbs(q); err == nil {
					leftDir = clean
				}
			}

			panes := wbui.Raw(
				`<div class="wb-opus-panes">` +
					renderWBOpusPaneHTML("left", "SRC", leftDir) +
					renderWBOpusPaneHTML("right", "DST", rightDir) +
					`</div>`,
			)

			viewer := wbui.Raw(
				`<div class="wb-opus-viewer" data-opus-viewer hidden>` +
					`<div class="wb-hbox wb-opus-viewer-bar">` +
					`<div class="wb-readout wb-grow" data-opus-viewer-title>Preview</div>` +
					`<button type="button" class="wb-mini-btn" data-opus-cmd="close-viewer">Close</button>` +
					`</div>` +
					`<pre class="wb-doc-view wb-opus-viewer-pre" data-opus-viewer-pre></pre>` +
					`</div>`,
			)

			cmdBank := wbui.Raw(
				`<div class="wb-opus-bank">` +
					`<button type="button" class="wb-btn" data-opus-cmd="all">All</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="none">None</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="toggle">Toggle</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="pattern">Pattern</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="swap">Swap</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="sync">Src=Dst</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="dotfiles">Dots</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="refresh">Refresh</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="copy" title="F5">Copy</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="copy-as">Copy As</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="move" title="F6">Move</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="rename">Rename</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="mkdir" title="F7">MakeDir</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="touch">NewFile</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="delete" title="F8">Delete</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="read">Read</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="hexread">HexRead</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="getsizes">GetSizes</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="chmod">Protect</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="archive">Archive</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="upload">Upload</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="download">Download</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="shell">Shell</button>` +
					`<button type="button" class="wb-btn" data-opus-cmd="parent">Parent</button>` +
					`</div>`,
			)

			statusBar := wbui.Raw(
				`<div class="wb-readout wb-readout-white wb-opus-status" data-opus-status>` +
					`WBOpus ready — Click pane to switch SRC/DST, click rows to toggle select, double-click to open (Tab/F5/F6/F7/F8)` +
					`</div>`,
			)

			return wbui.Raw(fmt.Sprintf(
				`<div class="wb-opus-root" id="wbopus-%s" data-wbopus="%s" data-left-dir="%s" data-right-dir="%s" tabindex="0">%s%s%s%s</div>`,
				id, id, htmlEscape(leftDir), htmlEscape(rightDir),
				panes.Render(), viewer.Render(), cmdBank.Render(), statusBar.Render(),
			))
		},
	}
}
