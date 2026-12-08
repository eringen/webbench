package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
	if st.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		_ = os.Remove(dst)
		return os.Symlink(target, dst)
	}
	if st.IsDir() {
		if err := os.MkdirAll(dst, st.Mode().Perm()); err != nil {
			return err
		}
		children, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, c := range children {
			if err := wbOpusCopyEntry(filepath.Join(src, c.Name()), filepath.Join(dst, c.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, st.Mode().Perm())
	if err != nil {
		return err
	}
	_, cerr := io.Copy(out, in)
	werr := out.Close()
	if cerr != nil {
		return cerr
	}
	return werr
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

func wbOpusCreateZip(items []string, dstPath string) (int, error) {
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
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
			src, err := os.Open(path)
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
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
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
			src, err := os.Open(path)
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
	f, err := os.Open(path)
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
