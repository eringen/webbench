package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"webbench/pkg/wbui"
)

func newUnpackerApp() *wbui.App {
	return &wbui.App{
		ID:      "unpacker",
		Name:    "Unpacker",
		Icon:    "tool",
		Width:   620,
		Height:  430,
		Comment: "Browse and extract archives",
		Render: func(*http.Request) wbui.Node {
			content := wbui.VBox(
				wbui.BevelBox("Archive & Destination",
					wbui.Field("Archive", wbui.Raw(`<div class="wb-string-wrap"><input class="wb-string" data-source readonly placeholder="Select an archive..."></div>`)),
					wbui.Field("Destination", wbui.Raw(`<div class="wb-string-wrap"><input class="wb-string" data-dest readonly placeholder="Select a destination drawer..."></div>`)),
				),
				wbui.HBox(
					wbui.Raw(`<button type="button" class="wb-btn" data-pick="file">Browse archives…</button>`),
					wbui.Raw(`<button type="button" class="wb-btn" data-pick="directory">Choose drawer…</button>`),
					wbui.Raw(`<button type="button" class="wb-btn" data-extract>Extract</button>`),
				),
				wbui.BevelBox("Archive Contents & Output",
					wbui.Raw(`<pre class="wb-doc-view wb-unpacker-output" aria-live="polite" data-result>Choose an archive to preview its contents.</pre>`),
				),
			)
			return wbui.Raw(`<div data-unpacker>` + content.Render() + `</div>`)
		},
	}
}

func pickerHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		http.Error(w, "GET required", 405)
		return
	}
	dir := r.URL.Query().Get("path")
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	if !filepath.IsAbs(dir) {
		http.Error(w, "Absolute path required", 400)
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	type item struct {
		Name      string
		Directory bool
	}
	items := []item{}
	for _, e := range entries {
		if e.IsDir() || e.Type().IsRegular() {
			items = append(items, item{e.Name(), e.IsDir()})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"path": filepath.Clean(dir), "parent": filepath.Dir(dir), "entries": items})
}

func unpackHandler(w http.ResponseWriter, r *http.Request) {
	extract := r.Method == "POST"
	if !extract && r.Method != "GET" {
		http.Error(w, "Unsupported method", 405)
		return
	}
	if sess := sessionFromRequest(r); sess == nil || sess.UID != strconv.Itoa(os.Geteuid()) {
		http.Error(w, "Forbidden", 403)
		return
	}
	source := r.URL.Query().Get("source")
	dest := r.URL.Query().Get("dest")
	if !filepath.IsAbs(source) || (extract && !filepath.IsAbs(dest)) {
		http.Error(w, "Absolute path required", 400)
		return
	}
	root := ""
	var err error
	if extract {
		root, err = os.MkdirTemp(dest, filepath.Base(source)+"-")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	names, err := unpackArchive(source, root)
	if err != nil {
		if root != "" {
			os.RemoveAll(root)
		}
		http.Error(w, err.Error(), 400)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if extract {
		fmt.Fprintf(w, "Extracted to %s", root)
	} else {
		fmt.Fprint(w, strings.Join(names, "\n"))
	}
}

func unpackArchive(source, root string) ([]string, error) {
	st, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("select a regular archive file")
	}
	f, err := os.Open(source)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var names []string
	remaining := int64(512 << 20)
	entry := func(name string, dir bool, r io.Reader, size int64) error {
		name = strings.TrimSuffix(name, "/")
		if !filepath.IsLocal(name) || len(name) > 4096 || len(names) >= 10000 {
			return errors.New("invalid archive path or too many entries")
		}
		names = append(names, name)
		if dir {
			if root != "" {
				return os.MkdirAll(filepath.Join(root, name), 0700)
			}
			return nil
		}
		if size > remaining {
			return errors.New("archive exceeds 512 MiB")
		}
		if root == "" {
			if size >= 0 {
				remaining -= size
			}
			return nil
		}
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		n, err := io.Copy(out, io.LimitReader(r, remaining+1))
		closeErr := out.Close()
		remaining -= n
		if remaining < 0 {
			return errors.New("archive exceeds 512 MiB")
		}
		return errors.Join(err, closeErr)
	}
	lower := strings.ToLower(source)
	if strings.HasSuffix(lower, ".zip") {
		z, err := zip.NewReader(f, st.Size())
		if err != nil {
			return nil, err
		}
		for _, v := range z.File {
			if !v.Mode().IsRegular() && !v.FileInfo().IsDir() {
				return nil, errors.New("unsupported special archive member")
			}
			rd, err := v.Open()
			if err != nil {
				return nil, err
			}
			err = entry(v.Name, v.FileInfo().IsDir(), rd, int64(v.UncompressedSize64))
			rd.Close()
			if err != nil {
				return nil, err
			}
		}
		return names, nil
	}
	var reader io.Reader = f
	if strings.HasSuffix(lower, ".gz") || strings.HasSuffix(lower, ".tgz") {
		g, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer g.Close()
		reader = g
		if !strings.HasSuffix(lower, ".tar.gz") && !strings.HasSuffix(lower, ".tgz") {
			name := filepath.Base(source)
			err = entry(name[:len(name)-3], false, g, -1)
			return names, err
		}
	} else if !strings.HasSuffix(lower, ".tar") {
		return nil, errors.New("unsupported archive type")
	}
	tr := tar.NewReader(reader)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg {
			return nil, errors.New("unsupported special archive member")
		}
		if err = entry(h.Name, h.Typeflag == tar.TypeDir, tr, h.Size); err != nil {
			return nil, err
		}
	}
}
