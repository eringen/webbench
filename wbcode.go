package main

import (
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
	"sync"
	"unicode/utf8"

	"webbench/pkg/wbui"
)

type wbCodeSettings struct {
	TabSize      int    `json:"tabSize"`
	InsertSpaces bool   `json:"insertSpaces"`
	WordWrap     bool   `json:"wordWrap"`
	LineNumbers  bool   `json:"lineNumbers"`
	AutoSave     bool   `json:"autoSave"`
	ShowHidden   bool   `json:"showHidden"`
	Shell        string `json:"shell"`
}

type wbCodeState struct {
	Workspace   string            `json:"workspace"`
	OpenFiles   []string          `json:"openFiles"`
	Active      string            `json:"active"`
	Expanded    []string          `json:"expanded,omitempty"`
	TermOpen    *bool             `json:"termOpen,omitempty"`
	SideTab     string            `json:"sideTab,omitempty"`
	SearchQuery string            `json:"searchQuery,omitempty"`
	Drafts      map[string]string `json:"drafts,omitempty"`
	Cursor      map[string]int    `json:"cursor,omitempty"`
	Scroll      map[string]int    `json:"scroll,omitempty"`
}

type wbCodePaths struct {
	Root         string
	ConfigDir    string
	DataDir      string
	CacheDir     string
	SettingsFile string
	StateFile    string
}

type wbCodeEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

type wbCodeSearchHit struct {
	Path string `json:"path"`
	Rel  string `json:"rel"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

var wbCodeMu sync.Mutex

func projectWBCodePaths(root string) wbCodePaths {
	base := filepath.Join(root, "wbcode")
	return wbCodePaths{
		Root:         base,
		ConfigDir:    filepath.Join(base, "config"),
		DataDir:      filepath.Join(base, "data"),
		CacheDir:     filepath.Join(base, "cache"),
		SettingsFile: filepath.Join(base, "config", "settings.json"),
		StateFile:    filepath.Join(base, "data", "state.json"),
	}
}

func defaultWBCodeSettings() wbCodeSettings {
	return wbCodeSettings{
		TabSize:      2,
		InsertSpaces: true,
		WordWrap:     false,
		LineNumbers:  true,
		AutoSave:     false,
		ShowHidden:   false,
		Shell:        "fish (project-local)",
	}
}

func ensureWBCodeStorage(root string) (wbCodePaths, error) {
	p := projectWBCodePaths(root)
	for _, d := range []string{p.ConfigDir, p.DataDir, p.CacheDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return p, err
		}
	}
	if !fileExists(p.SettingsFile) {
		b, _ := json.MarshalIndent(defaultWBCodeSettings(), "", "  ")
		_ = os.WriteFile(p.SettingsFile, append(b, '\n'), 0644)
	}
	if !fileExists(p.StateFile) {
		t := true
		ws := root
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			ws = home
		}
		b, _ := json.MarshalIndent(wbCodeState{Workspace: ws, TermOpen: &t, SideTab: "explorer"}, "", "  ")
		_ = os.WriteFile(p.StateFile, append(b, '\n'), 0644)
	}
	return p, nil
}

func loadWBCodeSettings(root string) wbCodeSettings {
	wbCodeMu.Lock()
	defer wbCodeMu.Unlock()
	p, _ := ensureWBCodeStorage(root)
	cfg := defaultWBCodeSettings()
	if data, err := os.ReadFile(p.SettingsFile); err == nil {
		_ = json.Unmarshal(data, &cfg)
	}
	if cfg.TabSize < 1 || cfg.TabSize > 8 {
		cfg.TabSize = 2
	}
	cfg.Shell = "fish (project-local)"
	return cfg
}

func saveWBCodeSettings(root string, cfg wbCodeSettings) error {
	wbCodeMu.Lock()
	defer wbCodeMu.Unlock()
	p, err := ensureWBCodeStorage(root)
	if err != nil {
		return err
	}
	if cfg.TabSize < 1 || cfg.TabSize > 8 {
		cfg.TabSize = 2
	}
	cfg.Shell = "fish (project-local)"
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p.SettingsFile, append(b, '\n'), 0644)
}

func loadWBCodeState(root string) wbCodeState {
	wbCodeMu.Lock()
	defer wbCodeMu.Unlock()
	p, _ := ensureWBCodeStorage(root)
	var st wbCodeState
	if data, err := os.ReadFile(p.StateFile); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	if st.Workspace == "" || !fileExists(st.Workspace) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			st.Workspace = home
		} else {
			st.Workspace = root
		}
	}
	return st
}

func saveWBCodeState(root string, st wbCodeState) error {
	wbCodeMu.Lock()
	defer wbCodeMu.Unlock()
	p, err := ensureWBCodeStorage(root)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p.StateFile, append(b, '\n'), 0644)
}

func newWBCodeApp() *wbui.App {
	return &wbui.App{
		ID:      "wbcode",
		Name:    "WBCode",
		Icon:    "tool",
		Width:   1040,
		Height:  660,
		Comment: "Statically linked browser IDE with host filesystem & local fish terminal",
		Render: func(r *http.Request) wbui.Node {
			id := wbui.NextWindowID()
			st := loadWBCodeState(projectRoot)
			ws := r.URL.Query().Get("dir")
			if ws != "" && filepath.IsAbs(ws) && fileExists(ws) {
				st.Workspace = filepath.Clean(ws)
			}
			return wbui.Raw(fmt.Sprintf(
				`<div class="wb-code-root" id="wbcode-%s" data-wbcode="%s" data-workspace="%s">`+
					`<div class="wb-hbox wb-code-topbar">`+
					`<button type="button" class="wb-btn" data-wbc-act="open-folder">Open Folder…</button>`+
					`<button type="button" class="wb-btn" data-wbc-act="new-file">+File</button>`+
					`<button type="button" class="wb-btn" data-wbc-act="new-folder">+Folder</button>`+
					`<button type="button" class="wb-btn" data-wbc-act="save">Save</button>`+
					`<button type="button" class="wb-btn" data-wbc-act="quick-open">Quick Open</button>`+
					`<button type="button" class="wb-btn" data-wbc-act="toggle-term">Fish Terminal</button>`+
					`<button type="button" class="wb-btn" data-wbc-act="settings">Settings</button>`+
					`<div class="wb-readout wb-grow wb-code-wspath" data-wbc-wspath>%s</div>`+
					`</div>`+
					`<div class="wb-code-main">`+
					`<aside class="wb-code-sidebar">`+
					`<div class="wb-tab-bar wb-code-side-tabs">`+
					`<button type="button" class="wb-tab-btn active" data-wbc-side="explorer">Explorer</button>`+
					`<button type="button" class="wb-tab-btn" data-wbc-side="search">Search</button>`+
					`</div>`+
					`<div class="wb-code-side-panel active" data-wbc-side-panel="explorer">`+
					`<div class="wb-code-tree" data-wbc-tree>Loading workspace...</div>`+
					`</div>`+
					`<div class="wb-code-side-panel" data-wbc-side-panel="search">`+
					`<div class="wb-vbox">`+
					`<div class="wb-hbox"><div class="wb-string-wrap wb-grow"><input class="wb-string" data-wbc-search-in placeholder="Search in workspace..."></div><button type="button" class="wb-btn" data-wbc-act="run-search">Find</button></div>`+
					`<div class="wb-code-search-results" data-wbc-search-out>Enter text and click Find.</div>`+
					`</div>`+
					`</div>`+
					`</aside>`+
					`<section class="wb-code-editor-col">`+
					`<div class="wb-code-tabs" data-wbc-tabs></div>`+
					`<div class="wb-code-editor-wrap" data-wbc-editor-wrap>`+
					`<div class="wb-code-gutter" data-wbc-gutter aria-hidden="true">1</div>`+
					`<div class="wb-code-surface">`+
					`<pre class="wb-code-highlight" data-wbc-highlight aria-hidden="true"></pre>`+
					`<textarea class="wb-code-textarea" data-wbc-textarea spellcheck="false" autocomplete="off" autocapitalize="off" placeholder="Select a file from Explorer or click +File to begin..."></textarea>`+
					`</div>`+
					`</div>`+
					`<div class="wb-code-settings-pane" data-wbc-settings hidden></div>`+
					`<div class="wb-code-term-pane" data-wbc-term-pane>`+
					`<div class="wb-win-subbar wb-code-term-bar">`+
					`<span class="wb-subbar-info">Integrated Terminal (project-local fish)</span>`+
					`<span class="wb-subbar-actions">`+
					`<button type="button" class="wb-mini-btn" data-wbc-term-op="int">Ctrl+C</button>`+
					`<button type="button" class="wb-mini-btn" data-wbc-term-op="clear">Clear</button>`+
					`<button type="button" class="wb-mini-btn" data-wbc-term-op="restart">Restart</button>`+
					`</span>`+
					`</div>`+
					`<pre class="wb-term-screen wb-code-term-screen" id="term-wbcode-%s" data-term="wbcode-%s" data-dir="%s" tabindex="0" aria-label="WBCode Integrated Fish Shell">Starting project-local fish PTY...</pre>`+
					`</div>`+
					`</section>`+
					`</div>`+
					`<div class="wb-hbox wb-code-statusbar">`+
					`<div class="wb-readout wb-grow" data-wbc-status>WBCode ready (configs isolated in ./wbcode/)</div>`+
					`<div class="wb-readout" data-wbc-cursor>Ln 1, Col 1</div>`+
					`<div class="wb-readout" data-wbc-lang>Plain Text</div>`+
					`</div>`+
					`</div>`,
				id, id, htmlEscape(st.Workspace), htmlEscape(st.Workspace), id, id, htmlEscape(st.Workspace),
			))
		},
	}
}

func requireWBCodeOwner(w http.ResponseWriter, r *http.Request) bool {
	sess := sessionFromRequest(r)
	if sess == nil || sess.UID != strconv.Itoa(os.Geteuid()) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func listWBCodeDir(dir string, showHidden bool) ([]wbCodeEntry, error) {
	clean := filepath.Clean(dir)
	if !filepath.IsAbs(clean) {
		return nil, errors.New("absolute path required")
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		return nil, err
	}
	var out []wbCodeEntry
	for _, e := range entries {
		name := e.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		isDir := e.IsDir()
		full := filepath.Join(clean, name)
		if e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(full); err == nil {
				isDir = st.IsDir()
				info = st
			}
		}
		out = append(out, wbCodeEntry{
			Name:  name,
			Path:  full,
			IsDir: isDir,
			Size:  info.Size(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	if len(out) > 400 {
		out = out[:400]
	}
	return out, nil
}

func searchWBCodeWorkspace(workspace, query string, showHidden bool) ([]wbCodeSearchHit, error) {
	workspace = filepath.Clean(workspace)
	if !filepath.IsAbs(workspace) {
		return nil, errors.New("absolute workspace path required")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	lowerQ := strings.ToLower(query)
	var hits []wbCodeSearchHit
	const maxHits = 120
	const maxFileSize = 512 * 1024

	_ = filepath.WalkDir(workspace, func(path string, d os.DirEntry, err error) error {
		if err != nil || len(hits) >= maxHits {
			return nil
		}
		name := d.Name()
		if path != workspace {
			if !showHidden && strings.HasPrefix(name, ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() && (name == ".git" || name == "node_modules" || name == "dist" || name == "vendor-fish" || name == "browser") {
				return filepath.SkipDir
			}
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileSize {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || !utf8.Valid(data) {
			return nil
		}
		rel, _ := filepath.Rel(workspace, path)
		for idx, line := range strings.Split(string(data), "\n") {
			if strings.Contains(strings.ToLower(line), lowerQ) {
				trimmed := strings.TrimSpace(line)
				if len(trimmed) > 140 {
					trimmed = trimmed[:140] + "…"
				}
				hits = append(hits, wbCodeSearchHit{
					Path: path,
					Rel:  filepath.ToSlash(rel),
					Line: idx + 1,
					Text: trimmed,
				})
				if len(hits) >= maxHits {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	return hits, nil
}

func mountWBCodeEndpoints(mux *http.ServeMux) {
	// List directory entries for File Explorer tree
	mux.HandleFunc("/api/wbcode/tree", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !requireWBCodeOwner(w, r) {
			return
		}
		dir := r.URL.Query().Get("path")
		if dir == "" {
			dir = loadWBCodeState(projectRoot).Workspace
		}
		cfg := loadWBCodeSettings(projectRoot)
		items, err := listWBCodeDir(dir, cfg.ShowHidden)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"path": filepath.Clean(dir), "entries": items})
	})

	// Read or write a host file
	mux.HandleFunc("/api/wbcode/file", func(w http.ResponseWriter, r *http.Request) {
		if !requireWBCodeOwner(w, r) {
			return
		}
		p := filepath.Clean(r.URL.Query().Get("path"))
		if !filepath.IsAbs(p) {
			http.Error(w, "absolute path required", http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodGet:
			info, err := os.Stat(p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			if info.IsDir() {
				http.Error(w, "path is a directory", http.StatusBadRequest)
				return
			}
			if info.Size() > 4*1024*1024 {
				http.Error(w, "file exceeds 4 MiB editor limit", http.StatusBadRequest)
				return
			}
			data, err := os.ReadFile(p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if !utf8.Valid(data) {
				http.Error(w, "binary file cannot be edited as UTF-8 text", http.StatusUnsupportedMediaType)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(data)

		case http.MethodPost:
			body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mode := os.FileMode(0644)
			if st, err := os.Stat(p); err == nil {
				mode = st.Mode().Perm()
			}
			if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := os.WriteFile(p, body, mode); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			watchDir(filepath.Dir(p))
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintf(w, "Saved %s (%d bytes)", filepath.Base(p), len(body))

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// Workspace-wide text search
	mux.HandleFunc("/api/wbcode/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !requireWBCodeOwner(w, r) {
			return
		}
		ws := r.URL.Query().Get("workspace")
		q := r.URL.Query().Get("q")
		cfg := loadWBCodeSettings(projectRoot)
		hits, err := searchWBCodeWorkspace(ws, q, cfg.ShowHidden)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(hits)
	})

	// Project-local isolated settings (./wbcode/config/settings.json)
	mux.HandleFunc("/api/wbcode/settings", func(w http.ResponseWriter, r *http.Request) {
		if !requireWBCodeOwner(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(loadWBCodeSettings(projectRoot))
		case http.MethodPost:
			var cfg wbCodeSettings
			if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&cfg); err != nil {
				http.Error(w, "invalid settings JSON", http.StatusBadRequest)
				return
			}
			if err := saveWBCodeSettings(projectRoot, cfg); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(loadWBCodeSettings(projectRoot))
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// Project-local isolated workspace state (./wbcode/data/state.json)
	mux.HandleFunc("/api/wbcode/state", func(w http.ResponseWriter, r *http.Request) {
		if !requireWBCodeOwner(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(loadWBCodeState(projectRoot))
		case http.MethodPost:
			var st wbCodeState
			if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&st); err != nil {
				http.Error(w, "invalid state JSON", http.StatusBadRequest)
				return
			}
			if err := saveWBCodeState(projectRoot, st); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
