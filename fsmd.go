package main

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"webbench/pkg/wbui"
)

type FSNode struct {
	Kind       string
	Name       string
	Path       string
	AmigaPath  string
	ParentPath string
	Meta       map[string]string
	Children   []*FSNode
	Content    string
}

type FSTree struct {
	Meta   map[string]string
	Roots  []*FSNode
	ByPath map[string]*FSNode
}

var (
	mdHeadingRe = regexp.MustCompile(`^(#{2,6})\s+(Drive|Folder|Drawer|File):\s*(.+?)\s*$`)
	mdMetaRe    = regexp.MustCompile(`^-\s+([a-zA-Z0-9_-]+):\s*(.*)$`)
)

func loadFilesystemTree(fsFile string) *FSTree {
	raw, _ := os.ReadFile(fsFile)
	return parseFilesystemMD(string(raw))
}

func parseFilesystemMD(md string) *FSTree {
	tree := &FSTree{
		Meta:   map[string]string{},
		ByPath: map[string]*FSNode{},
	}
	type frame struct {
		level int
		node  *FSNode
	}
	var stack []frame
	var cur *FSNode
	var contentLines []string
	inFence, hasBody := false, false

	flush := func() {
		if cur != nil {
			cur.Content = strings.TrimRight(strings.Join(contentLines, "\n"), "\n")
			contentLines = nil
		}
	}

	for _, line := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		if inFence {
			if strings.TrimSpace(line) == "```" {
				inFence = false
			} else if cur != nil {
				contentLines = append(contentLines, line)
			}
			continue
		}
		if strings.HasPrefix(line, "```") {
			inFence = true
			hasBody = true
			continue
		}
		if h := mdHeadingRe.FindStringSubmatch(line); h != nil {
			flush()
			level := len(h[1])
			kw := strings.ToLower(h[2])
			kind := "folder"
			if kw == "drive" {
				kind = "drive"
			} else if kw == "file" {
				kind = "file"
			}
			name := strings.TrimSpace(h[3])
			for len(stack) > 0 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			var parent *FSNode
			if len(stack) > 0 {
				parent = stack[len(stack)-1].node
			}
			path := name
			amigaPath := name + ":"
			parentPath := ""
			if parent != nil {
				path = parent.Path + "/" + name
				parentPath = parent.Path
				if parent.ParentPath == "" {
					amigaPath = parent.Name + ":" + name
				} else {
					amigaPath = parent.AmigaPath + "/" + name
				}
			}
			node := &FSNode{
				Kind:       kind,
				Name:       name,
				Path:       path,
				AmigaPath:  amigaPath,
				ParentPath: parentPath,
				Meta:       map[string]string{},
			}
			if parent != nil {
				parent.Children = append(parent.Children, node)
			} else {
				tree.Roots = append(tree.Roots, node)
			}
			tree.ByPath[path] = node
			stack = append(stack, frame{level: level, node: node})
			cur = node
			hasBody = false
			continue
		}
		if !hasBody {
			if m := mdMetaRe.FindStringSubmatch(line); m != nil {
				k, v := strings.ToLower(m[1]), strings.TrimSpace(m[2])
				if cur != nil {
					cur.Meta[k] = v
				} else {
					tree.Meta[k] = v
				}
				continue
			}
		}
		if cur != nil && cur.Kind == "file" && (hasBody || strings.TrimSpace(line) != "") {
			hasBody = true
			contentLines = append(contentLines, line)
		}
	}
	flush()

	for _, n := range tree.ByPath {
		if n.Meta["icon"] == "" {
			switch n.Kind {
			case "drive":
				n.Meta["icon"] = "disk"
			case "folder":
				n.Meta["icon"] = "drawer"
			default:
				n.Meta["icon"] = "doc"
			}
		}
		if n.Meta["flags"] == "" {
			n.Meta["flags"] = "----rwed"
		}
		if n.Meta["date"] == "" {
			n.Meta["date"] = "14-Jul-94 12:00:00"
		}
		if n.Kind == "file" && n.Meta["size"] == "" {
			n.Meta["size"] = strconv.Itoa(len(n.Content))
		}
	}
	return tree
}

// resolveNode finds a node either directly in filesystem.md or by walking deeper
// into a real OS directory rooted at an ancestor in filesystem.md.
func resolveNode(tree *FSTree, nodePath string) *FSNode {
	if n := tree.ByPath[nodePath]; n != nil {
		return n
	}
	// Walk ancestors to see if nodePath descends from a realpath-backed root/folder
	parts := strings.Split(nodePath, "/")
	for i := len(parts) - 1; i >= 1; i-- {
		ancPath := strings.Join(parts[:i], "/")
		anc := tree.ByPath[ancPath]
		if anc == nil || anc.Meta["realpath"] == "" {
			continue
		}
		relElems := parts[i:]
		fullOS := filepath.Join(append([]string{anc.Meta["realpath"]}, relElems...)...)
		info, err := os.Stat(fullOS)
		if err != nil {
			return nil
		}
		kind := "file"
		if info.IsDir() {
			kind = "folder"
		}
		name := parts[len(parts)-1]
		parentLogical := strings.Join(parts[:len(parts)-1], "/")
		amiga := anc.AmigaPath
		for j, seg := range relElems {
			if anc.ParentPath == "" && j == 0 {
				amiga = anc.Name + ":" + seg
			} else {
				amiga += "/" + seg
			}
		}
		ic := "drawer"
		if !info.IsDir() {
			ic = classifyFileIcon(name, info.Mode())
		}
		return &FSNode{
			Kind:       kind,
			Name:       name,
			Path:       nodePath,
			AmigaPath:  amiga,
			ParentPath: parentLogical,
			Meta: map[string]string{
				"icon":     ic,
				"flags":    modeToAmigaFlags(info.Mode()),
				"date":     info.ModTime().Format("02-Jan-06 15:04:05"),
				"size":     strconv.FormatInt(info.Size(), 10),
				"realpath": fullOS,
			},
		}
	}
	return nil
}

func childrenForNode(tree *FSTree, n *FSNode) []*FSNode {
	if n == nil {
		return nil
	}
	if n.Meta["realpath"] == "" {
		return n.Children
	}
	dirPath := n.Meta["realpath"]
	watchDir(dirPath)
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return n.Children
	}
	var out []*FSNode
	for _, e := range entries {
		name := e.Name()
		if !showDots && strings.HasPrefix(name, ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		isDir := e.IsDir()
		full := filepath.Join(dirPath, name)
		if e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(full); err == nil {
				isDir = st.IsDir()
				info = st
			}
		}
		cleanName := sanitizeHeading(name)
		childPath := n.Path + "/" + name
		amiga := n.AmigaPath + "/" + cleanName
		if n.ParentPath == "" {
			amiga = n.Name + ":" + cleanName
		}
		kind, ic := "file", classifyFileIcon(name, info.Mode())
		if isDir {
			kind, ic = "folder", "drawer"
			if strings.EqualFold(name, "Trash") || strings.EqualFold(name, "Trashcan") {
				ic = "trash"
			}
		}
		out = append(out, &FSNode{
			Kind:       kind,
			Name:       cleanName,
			Path:       childPath,
			AmigaPath:  amiga,
			ParentPath: n.Path,
			Meta: map[string]string{
				"icon":     ic,
				"flags":    modeToAmigaFlags(info.Mode()),
				"date":     info.ModTime().Format("02-Jan-06 15:04:05"),
				"size":     strconv.FormatInt(info.Size(), 10),
				"realpath": full,
			},
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Kind == "folder") != (out[j].Kind == "folder") {
			return out[i].Kind == "folder"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	if len(out) > 250 {
		out = out[:250]
	}
	return out
}

func imageMIMEForPath(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".ico":
		return "image/x-icon"
	case ".avif":
		return "image/avif"
	case ".svg":
		return "image/svg+xml"
	default:
		return ""
	}
}

func renderNodeIcon(n *FSNode) wbui.Node {
	encP := url.QueryEscape(n.Path)
	sel := fmt.Sprintf("desktop select: %s; menubar wb-menu: none", encP)
	dbl := fmt.Sprintf("windows get: /api/open?path=%s apply: append; menubar wb-menu: none", encP)
	return wbui.Icon(n.Name, n.Meta["icon"], n.Path, n.Meta["realpath"], sel, dbl)
}

func renderDrawerContent(tree *FSTree, n *FSNode, mode string) wbui.Node {
	kids := append([]*FSNode(nil), childrenForNode(tree, n)...)
	switch mode {
	case "name":
		sort.Slice(kids, func(i, j int) bool { return strings.ToLower(kids[i].Name) < strings.ToLower(kids[j].Name) })
	case "size":
		sort.Slice(kids, func(i, j int) bool {
			si, _ := strconv.ParseInt(kids[i].Meta["size"], 10, 64)
			sj, _ := strconv.ParseInt(kids[j].Meta["size"], 10, 64)
			return sj < si
		})
	}
	if len(kids) == 0 {
		return wbui.Raw(`<div class="wb-empty-drawer">(Drawer is empty)</div>`)
	}
	if mode == "" || mode == "icon" {
		icons := make([]wbui.Node, 0, len(kids))
		for _, c := range kids {
			icons = append(icons, renderNodeIcon(c))
		}
		return wbui.IconGrid(icons...)
	}
	var rows strings.Builder
	for _, c := range kids {
		encP := url.QueryEscape(c.Path)
		sz := c.Meta["size"] + " bytes"
		if c.Kind == "folder" {
			sz = "Drawer"
		}
		rows.WriteString(fmt.Sprintf(
			`<tr class="wb-list-row" data-path="%s" data-realpath="%s" sender="desktop select: %s" dblsender="windows get: /api/open?path=%s apply: append"><td class="wb-list-kind">%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			htmlEscape(c.Path), htmlEscape(c.Meta["realpath"]), encP, encP,
			htmlEscape(c.Name), htmlEscape(sz), htmlEscape(c.Meta["flags"]), htmlEscape(c.Meta["date"]),
		))
	}
	return wbui.Raw(`<table class="wb-list-table"><thead><tr><th>Name</th><th>Size</th><th>Flags</th><th>Date</th></tr></thead><tbody>` + rows.String() + `</tbody></table>`)
}

func formatVolumeSubbar(tree *FSTree, n *FSNode) string {
	root := n
	for root != nil && root.ParentPath != "" && tree.ByPath[root.ParentPath] != nil {
		root = tree.ByPath[root.ParentPath]
	}
	capK, _ := strconv.ParseInt(strings.TrimSuffix(root.Meta["capacity"], "K"), 10, 64)
	usedK, _ := strconv.ParseInt(strings.TrimSuffix(root.Meta["used"], "K"), 10, 64)
	if capK <= 0 && n.Meta["realpath"] != "" {
		capK, usedK = statMountUsage(n.Meta["realpath"])
	}
	if capK <= 0 {
		capK, usedK = 880, 128
	}
	freeK := max64(0, capK-usedK)
	pct := min(100, int((usedK*100)/capK))
	return fmt.Sprintf("%d%% full, %s free, %s in use", pct, formatBytesShort(freeK*1024), formatBytesShort(usedK*1024))
}

func mountUIEndpoints(mux *http.ServeMux, fsFile string) {
	requireGet := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return false
		}
		return true
	}

	// Desktop root icons rendered from filesystem.md via pkg/wbui
	mux.HandleFunc("/api/desktop", func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		tree := loadFilesystemTree(fsFile)
		var out strings.Builder
		for _, root := range tree.Roots {
			out.WriteString(renderNodeIcon(root).Render())
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(out.String()))
	})

	// Drawer interior partial (Icon / Name / Size modes + live refresh)
	mux.HandleFunc("/api/drawer", func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		tree := loadFilesystemTree(fsFile)
		p := r.URL.Query().Get("path")
		mode := r.URL.Query().Get("mode")
		node := resolveNode(tree, p)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if node == nil {
			_, _ = w.Write([]byte(`<div class="wb-empty-drawer">(Drawer not found)</div>`))
			return
		}
		_, _ = w.Write([]byte(renderDrawerContent(tree, node, mode).Render()))
	})

	// Open any Drive, Drawer, File, or SDK App window via pkg/wbui
	mux.HandleFunc("/api/open", func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		tree := loadFilesystemTree(fsFile)
		p := r.URL.Query().Get("path")
		node := resolveNode(tree, p)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if node == nil {
			_, _ = w.Write([]byte(""))
			return
		}
		_, _ = w.Write([]byte(renderOpenWindow(w, r, fsFile, tree, node)))
	})

	// Icon Information requester window via pkg/wbui
	mux.HandleFunc("/api/info", func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		tree := loadFilesystemTree(fsFile)
		node := resolveNode(tree, r.URL.Query().Get("path"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if node == nil {
			_, _ = w.Write([]byte(""))
			return
		}
		_, _ = w.Write([]byte(renderInfoRequester(tree, node).Render()))
	})

	// System windows (about, shell, clock, rawfs, app) via pkg/wbui
	mux.HandleFunc("/api/win", func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		kind := r.URL.Query().Get("kind")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(renderSystemWindow(r, fsFile, kind)))
	})
}

func renderOpenWindow(w http.ResponseWriter, r *http.Request, fsFile string, tree *FSTree, n *FSNode) string {
	if s := n.Meta["sender"]; s != "" {
		wbui.SetTrigger(w, s)
		return ""
	}
	if winURL := n.Meta["winurl"]; winURL != "" {
		appID := filepath.Base(winURL)
		if strings.HasPrefix(winURL, "/api/prefs/") {
			return renderRegistryWindow(r, prefsRegistry, "/api/prefs", "prefs", appID, n.Name, n.Meta["comment"])
		}
		return renderSDKAppWindow(r, appID, n.Name, n.Meta["comment"])
	}
	if n.Meta["type"] == "app" && n.Meta["app"] == "shell" {
		return renderSystemWindow(r, fsFile, "shell")
	}
	if n.Meta["type"] == "app" && n.Meta["app"] == "clock" {
		return renderSystemWindow(r, fsFile, "clock")
	}
	if n.Meta["type"] == "source" {
		return renderSystemWindow(r, fsFile, "rawfs")
	}

	id := wbui.NextWindowID()
	encP := url.QueryEscape(n.Path)

	if n.Kind == "file" {
		if u := n.Meta["url"]; u != "" && n.Meta["realpath"] == "" {
			// Custom live/polled NixOS endpoint defined in filesystem.md
			var body wbui.Node
			if poll := n.Meta["poll"]; poll != "" {
				body = wbui.PollReceiver("live-"+id, u, "text", poll, "Polling "+u+"...")
			} else {
				wbui.SetTrigger(w, wbui.GetApply("live-"+id, u, "text"))
				body = wbui.Raw(fmt.Sprintf(`<pre class="wb-doc-view" receiver="live-%s">Loading %s...</pre>`, id, htmlEscape(u)))
			}
			return wbui.Window(wbui.WindowSpec{
				ID:            id,
				Key:           "file:" + n.Path,
				Title:         "MultiView: " + n.Name,
				Path:          n.Path,
				ParentPath:    n.ParentPath,
				SubbarInfo:    u,
				SubbarActions: []wbui.Node{wbui.MiniButton("Reload", wbui.GetApply("live-"+id, u, "text"))},
				Width:         580,
				Height:        350,
				Body:          body,
			}).Render()
		}

		if rp := n.Meta["realpath"]; rp != "" {
			if mime := imageMIMEForPath(rp); mime != "" {
				rawURL := "/api/file/raw?path=" + url.QueryEscape(rp)
				imgActions := []wbui.Node{
					wbui.Raw(fmt.Sprintf(`<button type="button" class="wb-mini-btn" data-mv-zoom="%s">1:1</button>`, id)),
					wbui.MiniButton("Info", fmt.Sprintf("windows get: /api/info?path=%s apply: append", encP)),
				}
				body := wbui.Raw(fmt.Sprintf(
					`<div class="wb-multiview-stage is-loading" id="mv-stage-%s" data-mv-stage="%s">`+
						`<div class="wb-multiview-busy" data-mv-busy>`+
						`<section class="wb-bevelbox"><div class="wb-bevelbox-title">MultiView Busy</div><div class="wb-vbox">`+
						`<div class="wb-readout wb-readout-white" data-mv-busy-text>Loading %s...</div>`+
						`<div class="wb-gauge"><div class="wb-gauge-fill" style="width:100%%"></div><span class="wb-gauge-text">BUSY</span></div>`+
						`</div></section>`+
						`</div>`+
						`<img class="wb-multiview-img" data-mv-img src="%s" alt="%s">`+
						`</div>`,
					id, id, htmlEscape(n.Name), htmlEscape(rawURL), htmlEscape(n.Name),
				))
				return wbui.Window(wbui.WindowSpec{
					ID:            id,
					Key:           "file:" + n.Path,
					Title:         "MultiView: " + n.Name,
					Path:          n.Path,
					ParentPath:    n.ParentPath,
					RealPath:      rp,
					Width:         680,
					Height:        480,
					BodyClass:     "wb-multiview-img-body",
					SubbarInfo:    fmt.Sprintf("%s (%s | %s bytes)", n.AmigaPath, mime, n.Meta["size"]),
					SubbarActions: imgActions,
					Body:          body,
				}).Render()
			}
		}

		text := n.Content
		fileURL := ""
		var actions []wbui.Node
		if rp := n.Meta["realpath"]; rp != "" {
			preview, err := readFilePreview(rp, 128*1024)
			if err != nil {
				text = err.Error()
			} else {
				text = preview
			}
			fileURL = "/api/file?path=" + url.QueryEscape(rp)
			actions = append(actions,
				wbui.MiniButton("Edit", "windows edit-file: "+id),
				wbui.MiniButton("Save", "windows save-file: "+id),
			)
		}
		actions = append(actions, wbui.MiniButton("Info", fmt.Sprintf("windows get: /api/info?path=%s apply: append", encP)))
		if fileURL != "" {
			actions = append(actions, wbui.Raw(fmt.Sprintf(
				`<button type="button" class="wb-mini-btn" data-mv-reload="%s" sender="%s">Reload</button>`,
				id, htmlEscape(wbui.GetApply("live-"+id, fileURL, "text")),
			)))
		}
		return wbui.Window(wbui.WindowSpec{
			ID:            id,
			Key:           "file:" + n.Path,
			Title:         "MultiView: " + n.Name,
			Path:          n.Path,
			ParentPath:    n.ParentPath,
			RealPath:      n.Meta["realpath"],
			RefreshTarget: "live-" + id,
			RefreshURL:    fileURL,
			RefreshMode:   "text",
			Width:         600,
			Height:        360,
			SubbarInfo:    fmt.Sprintf("%s (%s bytes)", n.AmigaPath, n.Meta["size"]),
			SubbarActions: actions,
			Body:          wbui.Raw(fmt.Sprintf(`<pre class="wb-doc-view" receiver="live-%s">%s</pre>`, id, htmlEscape(text))),
		}).Render()
	}

	// Drive or Folder window
	var actions []wbui.Node
	if n.Meta["realpath"] != "" {
		actions = append(actions,
			wbui.MiniButton("+Drawer", "windows fs-mkdir: "+id),
			wbui.MiniButton("+File", "windows fs-touch: "+id),
			wbui.MiniButton("Upload", "windows fs-upload: "+id),
			wbui.MiniButton("Shell", fmt.Sprintf("windows get: /api/win?kind=shell&dir=%s apply: append", url.QueryEscape(n.Meta["realpath"]))),
		)
	}
	if n.ParentPath != "" {
		actions = append(actions, wbui.MiniButton("Parent", fmt.Sprintf("windows get: /api/open?path=%s apply: append", url.QueryEscape(n.ParentPath))))
	}
	drawerBase := "/api/drawer?path=" + encP
	actions = append(actions,
		wbui.MiniButton("Icon", wbui.GetApply("body-"+id, drawerBase+"&mode=icon", "inner")),
		wbui.MiniButton("Name", wbui.GetApply("body-"+id, drawerBase+"&mode=name", "inner")),
	)
	return wbui.Window(wbui.WindowSpec{
		ID:            id,
		Key:           "dir:" + n.Path,
		Title:         n.AmigaPath,
		Path:          n.Path,
		ParentPath:    n.ParentPath,
		RealPath:      n.Meta["realpath"],
		RefreshTarget: "body-" + id,
		RefreshURL:    drawerBase + "&mode=icon",
		RefreshMode:   "inner",
		Width:         580,
		Height:        330,
		SubbarInfo:    formatVolumeSubbar(tree, n),
		SubbarActions: actions,
		Body:          renderDrawerContent(tree, n, "icon"),
	}).Render()
}

func renderInfoRequester(tree *FSTree, n *FSNode) wbui.Node {
	flags := n.Meta["flags"]
	var checks strings.Builder
	for _, pair := range [][2]string{{"Script", "s"}, {"Archived", "a"}, {"Readable", "r"}, {"Writable", "w"}, {"Executable", "e"}, {"Deletable", "d"}} {
		on := strings.Contains(flags, pair[1])
		cls, mark := "", ""
		if on {
			cls, mark = " on", "x"
		}
		checks.WriteString(fmt.Sprintf(`<div class="wb-flag-box"><span class="wb-check%s">%s</span><span>%s</span></div>`, cls, mark, pair[0]))
	}
	sizeLine := ""
	if n.Kind == "file" {
		b, _ := strconv.ParseInt(n.Meta["size"], 10, 64)
		blocks := max64(1, (b+511)/512)
		sizeLine = fmt.Sprintf("%d bytes (%d blocks)", b, blocks)
	} else {
		sizeLine = fmt.Sprintf("%d items", len(childrenForNode(tree, n)))
	}
	hostPath := n.Meta["realpath"]
	if hostPath == "" {
		hostPath = "(filesystem.md virtual entry)"
	}
	content := wbui.VBox(
		wbui.Raw(fmt.Sprintf(
			`<div class="wb-info-top"><div class="wb-info-iconbox">%s</div><dl class="wb-info-meta">`+
				`<dt>Object:</dt><dd>%s</dd>`+
				`<dt>Host Path:</dt><dd>%s</dd>`+
				`<dt>Size:</dt><dd>%s</dd>`+
				`<dt>Modified:</dt><dd>%s</dd>`+
				`</dl></div>`,
			wbui.IconSVG(n.Meta["icon"]).Render(),
			htmlEscape(n.AmigaPath), htmlEscape(hostPath), htmlEscape(sizeLine), htmlEscape(n.Meta["date"]),
		)),
		wbui.BevelBox("Protection Bits ("+flags+")", wbui.Raw(`<div class="wb-flags-grid">`+checks.String()+`</div>`)),
		wbui.BevelBox("Comment", wbui.Text(orDefault(n.Meta["comment"], "-"))),
	)
	return wbui.EasyRequest("info:"+n.Path, "Information: "+n.Name, 490, 360, content)
}

func renderSDKAppWindow(r *http.Request, appID, fallbackTitle, fallbackComment string) string {
	return renderRegistryWindow(r, appRegistry, "/api/apps", "sdk", appID, fallbackTitle, fallbackComment)
}

func renderRegistryWindow(r *http.Request, reg *wbui.Registry, prefix, keyPrefix, appID, fallbackTitle, fallbackComment string) string {
	for _, a := range reg.Apps() {
		if a.ID == appID {
			id := wbui.NextWindowID()
			winURL := prefix + "/" + a.ID
			var body wbui.Node
			if a.Render != nil {
				body = a.Render(r)
			}
			return wbui.Window(wbui.WindowSpec{
				ID:            id,
				Key:           keyPrefix + ":" + a.ID,
				Title:         a.Name,
				Width:         a.Width,
				Height:        a.Height,
				SubbarInfo:    orDefault(a.Comment, a.Name),
				SubbarActions: []wbui.Node{wbui.MiniButton("Reload", wbui.GetApply("body-"+id, winURL, "inner"))},
				Body:          body,
			}).Render()
		}
	}
	return wbui.EasyRequest("err:app", orDefault(fallbackTitle, "App"), 400, 180, wbui.Text(orDefault(fallbackComment, "Unknown application"))).Render()
}

func renderSystemWindow(r *http.Request, fsFile, kind string) string {
	switch kind {
	case "about":
		tree := loadFilesystemTree(fsFile)
		ks := orDefault(tree.Meta["kickstart"], "40.68")
		wb := orDefault(tree.Meta["webbench"], "40.42")
		return wbui.EasyRequest("req:about", "About Webbench", 460, 235,
			wbui.BevelBox(fmt.Sprintf("Kickstart %s / Webbench %s", ks, wb),
				wbui.Text("Inspired by Amiga Workbench 3.1."),
				wbui.Text("Webbench 3.1 - Powered by Go, pkg/wbui, amigafonts & talkDOM."),
			),
		).Render()

	case "clock":
		return wbui.Window(wbui.WindowSpec{
			Key:    "app:clock",
			Title:  "Clock",
			Width:  280,
			Height: 240,
			Body:   wbui.ClockWidget(),
		}).Render()

	case "shell":
		id := wbui.NextWindowID()
		initDir := r.URL.Query().Get("dir")
		if initDir == "" {
			initDir = getShellCwd(id)
		}
		actURL := func(op string) string {
			return fmt.Sprintf("status post: /api/shell/action?id=%s&op=%s apply: text", id, op)
		}
		return wbui.Window(wbui.WindowSpec{
			ID:         id,
			Key:        "shell:" + id,
			Title:      "Webbench Shell: fish",
			Width:      680,
			Height:     370,
			BodyClass:  "wb-shell-body",
			SubbarInfo: fmt.Sprintf("[fish] %s", shortenHome(initDir)),
			SubbarActions: []wbui.Node{
				wbui.MiniButton("Ctrl+C", actURL("int")),
				wbui.MiniButton("Ctrl+D", actURL("eof")),
				wbui.MiniButton("Clear", actURL("clear")),
				wbui.MiniButton("Restart", actURL("restart")),
			},
			Body: wbui.Raw(fmt.Sprintf(
				`<pre class="wb-term-screen" id="term-%s" data-term="%s" data-dir="%s" tabindex="0" aria-label="Interactive Webbench Fish Shell">Starting project-local fish PTY...</pre>`,
				id, id, htmlEscape(initDir),
			)),
		}).Render()

	case "fishconfig", "fishhistory":
		fe := projectFishPaths(projectRoot)
		_ = ensureProjectFishConfig(fe)
		targetFile := fe.ConfigFile
		title := "MultiView: config.fish (./fish/config)"
		key := "raw:fishconfig"
		if kind == "fishhistory" {
			targetFile = fe.HistoryFile
			title = "MultiView: fish_history (./fish/data)"
			key = "raw:fishhistory"
		}
		raw, _ := os.ReadFile(targetFile)
		id := wbui.NextWindowID()
		fileURL := "/api/file?path=" + url.QueryEscape(targetFile)
		return wbui.Window(wbui.WindowSpec{
			ID:            id,
			Key:           key,
			Title:         title,
			RealPath:      targetFile,
			RefreshTarget: "live-" + id,
			RefreshURL:    fileURL,
			RefreshMode:   "text",
			Width:         620,
			Height:        370,
			SubbarInfo:    targetFile,
			SubbarActions: []wbui.Node{
				wbui.MiniButton("Edit", "windows edit-file: "+id),
				wbui.MiniButton("Save", "windows save-file: "+id),
				wbui.MiniButton("Reload", wbui.GetApply("live-"+id, fileURL, "text")),
			},
			Body: wbui.Raw(fmt.Sprintf(`<pre class="wb-doc-view" receiver="live-%s">%s</pre>`, id, htmlEscape(string(raw)))),
		}).Render()

	case "rawfs":
		raw, _ := os.ReadFile(fsFile)
		id := wbui.NextWindowID()
		return wbui.Window(wbui.WindowSpec{
			ID:            id,
			Key:           "raw:filesystem.md",
			Title:         "MultiView: filesystem.md",
			Width:         620,
			Height:        390,
			RefreshTarget: "live-" + id,
			RefreshURL:    "./filesystem.md",
			RefreshMode:   "text",
			SubbarInfo:    "Structured filesystem.md source",
			SubbarActions: []wbui.Node{wbui.MiniButton("Reload", wbui.GetApply("live-"+id, "./filesystem.md", "text"))},
			Body:          wbui.Raw(fmt.Sprintf(`<pre class="wb-doc-view" receiver="live-%s">%s</pre>`, id, htmlEscape(string(raw)))),
		}).Render()

	case "app":
		return renderSDKAppWindow(r, r.URL.Query().Get("id"), "", "")
	}
	return ""
}

func orDefault(v, def string) string {
	if v != "" {
		return v
	}
	return def
}
