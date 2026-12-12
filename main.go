package main

import (
	"bytes"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type Drive struct {
	Name      string
	Device    string
	Mount     string
	Icon      string
	CapacityK int64
	UsedK     int64
	IsDrawer  bool
	Comment   string
}

const refreshTrigger = "desktop get: /api/desktop apply: inner; windows refresh: all"

var (
	dfLineRe   = regexp.MustCompile(`^(.+?)\s+(\d+)\s+(\d+)\s+(\d+)\s+\d+%\s+(/.*)$`)
	pageSizeRe = regexp.MustCompile(`page size of (\d+) bytes`)

	fsMu     sync.Mutex
	showDots atomic.Bool

	watchMu       sync.Mutex
	watchedDirs   = map[string]bool{}
	lastWatchHash string

	shellMu  sync.Mutex
	shellCwd = map[string]string{}

	authUserMu       sync.RWMutex
	authenticatedUsr *user.User

	projectRoot   = mustGetwd()
	appRegistry   = buildAppRegistry()
	prefsRegistry = buildPrefsRegistry()
)

func setAuthenticatedUser(u *user.User) {
	authUserMu.Lock()
	authenticatedUsr = u
	authUserMu.Unlock()
}

func mustGetwd() string {
	d, err := os.Getwd()
	if err != nil || d == "" {
		return "."
	}
	return d
}

//go:embed index.html webbench.css wb.js ui fonts vendor-assets
var frontendFiles embed.FS

//go:embed login.html
var loginHTML []byte

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP/HTTPS listen address")
	fsFile := flag.String("fs", "filesystem.md", "Path to structured filesystem.md")
	staticDir := flag.String("dir", "", "Override embedded frontend with a static directory")
	useHTTPS := flag.Bool("https", false, "Serve over HTTPS (auto-generates self-signed TLS cert if -tls-cert is unset)")
	tlsCert := flag.String("tls-cert", "", "Path to TLS certificate PEM file")
	tlsKey := flag.String("tls-key", "", "Path to TLS private key PEM file")
	trustedProxies := flag.String("trusted-proxies", "", "Comma-separated trusted reverse proxy IPs/CIDRs allowed to set X-Forwarded-Proto")
	flag.StringVar(&allowedUsername, "allow-user", "", "Restrict login to a specific OS username (defaults to current process UID owner)")
	flag.BoolVar(&allowRootService, "allow-root", false, "Explicitly permit running Webbench as root (UID 0)")
	provisionOnly := flag.Bool("provision-fish", false, "Download/setup project-local portable fish in ./fish and exit")
	provisionChromium := flag.Bool("provision-chromium", false, "Download/setup portable Chrome for Testing in ./chromium/runtime and exit")
	flag.StringVar(&projectRoot, "project", projectRoot, "Project root directory holding ./fish/{runtime,config,data,cache}")
	dotfilesFlag := flag.Bool("dotfiles", false, "Include hidden dotfiles in drawers")
	flag.Parse()
	showDots.Store(*dotfilesFlag)

	if err := configureTrustedProxies(*trustedProxies); err != nil {
		log.Fatalf("security config error: %v", err)
	}

	// Check before creating directories, downloading runtimes or running tools.
	// Provision-only commands do not start a listener but still enforce UID policy.
	startupAddr := *addr
	if *provisionOnly || *provisionChromium {
		startupAddr = "127.0.0.1:0"
	}
	tlsEnabled := *useHTTPS || (*tlsCert != "" && *tlsKey != "")
	if err := validateStartupSecurity(startupAddr, tlsEnabled); err != nil {
		log.Fatalf("security check failed: %v", err)
	}

	if *provisionChromium {
		bin, ver, err := provisionPortableChromium(projectRoot, func(pct int, stage string) {
			fmt.Printf("[%3d%%] %s\n", pct, stage)
		})
		if err != nil {
			log.Fatalf("provision-chromium failed: %v", err)
		}
		fmt.Printf("Portable Chromium %s provisioned:\n  binary: %s\n", ver, bin)
		return
	}

	fe, fishErr := ensureLocalFish(projectRoot)
	if *provisionOnly {
		if fishErr != nil {
			log.Fatalf("provision-fish failed: %v", fishErr)
		}
		fmt.Printf("Portable fish provisioned:\n  binary : %s\n  config : %s\n  history: %s\n", fe.BinaryPath, fe.ConfigFile, fe.HistoryFile)
		return
	}

	if _, portStr, err := net.SplitHostPort(*addr); err == nil {
		webbenchListenPort, _ = strconv.Atoi(portStr)
	}
	if fishErr != nil {
		log.Printf("warning: portable fish setup failed: %v", fishErr)
	} else {
		log.Printf("portable fish ready: bin=%s config=%s history=%s", fe.BinaryPath, fe.ConfigFile, fe.HistoryFile)
	}

	if err := syncFilesystemMD(*fsFile); err != nil {
		log.Printf("warning: initial filesystem.md sync error: %v", err)
	} else {
		log.Printf("generated %s from host drives and current user", *fsFile)
	}
	lastWatchHash = computeWatchFingerprint()

	handler := newHandler(*fsFile, *staticDir)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 * 1024,
	}

	if *useHTTPS || (*tlsCert != "" && *tlsKey != "") {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if *tlsCert != "" && *tlsKey != "" {
			log.Printf("Webbench 3.1 listening securely on https://%s", *addr)
			srv.TLSConfig = tlsCfg
			log.Fatal(srv.ListenAndServeTLS(*tlsCert, *tlsKey))
		}
		cert, err := generateSelfSignedTLS()
		if err != nil {
			log.Fatalf("failed to generate self-signed TLS cert: %v", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
		srv.TLSConfig = tlsCfg
		log.Printf("Webbench 3.1 listening securely on https://%s (self-signed TLS)", *addr)
		ln, err := tls.Listen("tcp", *addr, tlsCfg)
		if err != nil {
			log.Fatal(err)
		}
		log.Fatal(srv.Serve(ln))
	}

	log.Printf("Webbench 3.1 listening on http://%s (authentication required)", *addr)
	log.Fatal(srv.ListenAndServe())
}

func newHandler(fsFile, staticDir string) http.Handler {
	mux := http.NewServeMux()
	mountAuthEndpoints(mux, fsFile)
	mux.HandleFunc("/api/docker", dockerHandler)
	mux.HandleFunc("/api/unpack", unpackHandler)
	mux.HandleFunc("/api/picker", pickerHandler)
	appRegistry.Mount(mux, "/api/apps")
	prefsRegistry.Mount(mux, "/api/prefs")
	mountUIEndpoints(mux, fsFile)
	mountShellEndpoints(mux, fsFile)
	mountBrowserEndpoints(mux)
	mountChromiumEndpoints(mux)
	mountWBCodeEndpoints(mux)
	mountWBOpusEndpoints(mux, fsFile)

	// Live top-bar memory readout (polled by talkDOM poll: 3s) + external filesystem change detector
	mux.HandleFunc("/api/mem", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if checkExternalChanges() {
			_ = syncFilesystemMD(fsFile)
			w.Header().Set("X-TalkDOM-Trigger", refreshTrigger)
		}
		sess := sessionFromRequest(r)
		ownerTok := ""
		if sess != nil {
			ownerTok = sess.Token
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(readMemoryBarLine(ownerTok)))
	})

	// Rescan host drives + current user drawer (mutates filesystem.md -> requires POST)
	mux.HandleFunc("/api/rescan", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		invalidateSystemSamples()
		if err := syncFilesystemMD(fsFile); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		markFingerprintCurrent()
		tree := loadFilesystemTree(fsFile)
		var out strings.Builder
		for _, root := range tree.Roots {
			out.WriteString(renderNodeIcon(root).Render())
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(out.String()))
	})

	// Stream deeper directory entries on demand as a structured filesystem.md fragment
	mux.HandleFunc("/api/dir", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rawPath := r.URL.Query().Get("path")
		if rawPath == "" {
			http.Error(w, "missing path", http.StatusBadRequest)
			return
		}
		clean := filepath.Clean(rawPath)
		if !filepath.IsAbs(clean) {
			http.Error(w, "path must be absolute", http.StatusBadRequest)
			return
		}
		watchDir(clean)
		var buf strings.Builder
		writeDirEntries(&buf, clean, 3)
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(buf.String()))
	})

	// Stream file content (or Amiga MultiView hex preview for binaries) to talkDOM get:/apply:
	mux.HandleFunc("/api/file", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rawPath := r.URL.Query().Get("path")
		if rawPath == "" {
			http.Error(w, "missing path", http.StatusBadRequest)
			return
		}
		clean := filepath.Clean(rawPath)
		if !filepath.IsAbs(clean) {
			http.Error(w, "path must be absolute", http.StatusBadRequest)
			return
		}
		watchDir(filepath.Dir(clean))
		data, err := readFilePreview(clean, 128*1024)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(data))
	})

	// Stream raw image bytes for Amiga MultiView image viewer (strictly image MIME allowlist + sandbox CSP)
	mux.HandleFunc("/api/file/raw", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rawPath := r.URL.Query().Get("path")
		if rawPath == "" {
			http.Error(w, "missing path", http.StatusBadRequest)
			return
		}
		clean := filepath.Clean(rawPath)
		if !filepath.IsAbs(clean) {
			http.Error(w, "path must be absolute", http.StatusBadRequest)
			return
		}
		mime := imageMIMEForPath(clean)
		if mime == "" {
			http.Error(w, "unsupported image type", http.StatusUnsupportedMediaType)
			return
		}
		st, err := os.Stat(clean)
		if err != nil || !st.Mode().IsRegular() {
			http.Error(w, "image not found", http.StatusNotFound)
			return
		}
		const maxImageBytes = 32 * 1024 * 1024
		if st.Size() > maxImageBytes {
			http.Error(w, "image too large (max 32 MiB)", http.StatusRequestEntityTooLarge)
			return
		}
		f, err := openRegularFile(clean)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		defer f.Close()

		watchDir(filepath.Dir(clean))
		w.Header().Set("Content-Type", mime)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; sandbox")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = io.Copy(w, io.LimitReader(f, maxImageBytes))
	})

	// Download any selected regular file as an attachment for Icons -> Download
	mux.HandleFunc("/api/file/download", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rawPath := r.URL.Query().Get("path")
		if rawPath == "" {
			http.Error(w, "missing path", http.StatusBadRequest)
			return
		}
		clean := filepath.Clean(rawPath)
		if !filepath.IsAbs(clean) {
			http.Error(w, "path must be absolute", http.StatusBadRequest)
			return
		}
		st, err := os.Stat(clean)
		if err != nil {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		if !st.Mode().IsRegular() {
			http.Error(w, "select a regular file to download", http.StatusBadRequest)
			return
		}
		f, err := openRegularFile(clean)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		defer f.Close()

		disp := mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(clean)})
		if disp == "" {
			disp = "attachment"
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", disp)
		w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = io.CopyN(w, f, st.Size())
	})

	// Upload a file directly into a drawer/directory from a folder window
	mux.HandleFunc("/api/file/upload", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sess := sessionFromRequest(r)
		if sess == nil || sess.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		rawDir := r.URL.Query().Get("dir")
		rawName := strings.TrimSpace(r.URL.Query().Get("name"))
		if rawDir == "" || rawName == "" {
			http.Error(w, "dir and name required", http.StatusBadRequest)
			return
		}
		if strings.ContainsAny(rawName, "/\\\x00") || rawName == "." || rawName == ".." {
			http.Error(w, "invalid filename", http.StatusBadRequest)
			return
		}
		cleanDir := filepath.Clean(rawDir)
		if !filepath.IsAbs(cleanDir) {
			http.Error(w, "dir must be absolute", http.StatusBadRequest)
			return
		}
		st, err := os.Stat(cleanDir)
		if err != nil || !st.IsDir() {
			http.Error(w, "destination directory not found", http.StatusBadRequest)
			return
		}

		const maxUploadBytes = 256 * 1024 * 1024
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)

		tmpFile, err := os.CreateTemp(cleanDir, ".wb-upload-*.tmp")
		if err != nil {
			http.Error(w, "cannot write to directory: "+err.Error(), http.StatusForbidden)
			return
		}
		tmpPath := tmpFile.Name()
		defer os.Remove(tmpPath)
		defer tmpFile.Close()
		dstPath := filepath.Join(cleanDir, rawName)
		cleanup := func() {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}

		n, copyErr := io.Copy(tmpFile, r.Body)
		if copyErr != nil {
			cleanup()
			writeBodyReadError(w, copyErr)
			return
		}
		mode := os.FileMode(0600)
		if info, err := os.Lstat(dstPath); err == nil {
			if !info.Mode().IsRegular() {
				http.Error(w, "destination must be a regular file", http.StatusBadRequest)
				return
			}
			mode = info.Mode().Perm()
		}
		if err := tmpFile.Chmod(mode); err != nil {
			http.Error(w, "cannot set file permissions", http.StatusInternalServerError)
			return
		}
		if err := tmpFile.Close(); err != nil {
			_ = os.Remove(tmpPath)
			http.Error(w, "upload close failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			_ = os.Remove(tmpPath)
			http.Error(w, "failed to save file: "+err.Error(), http.StatusInternalServerError)
			return
		}

		_ = syncFilesystemMD(fsFile)
		markFingerprintCurrent()
		w.Header().Set("X-TalkDOM-Trigger", refreshTrigger)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprintf(w, "Uploaded %s (%s)", rawName, formatBytesShort(n))
	})

	// Real filesystem manipulations (mkdir, touch, rename, copy, delete, write)
	mux.HandleFunc("/api/fs/op", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sess := sessionFromRequest(r)
		if sess == nil || sess.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		op := r.URL.Query().Get("op")
		targetPath := filepath.Clean(r.URL.Query().Get("path"))
		name := strings.TrimSpace(r.URL.Query().Get("name"))

		if !filepath.IsAbs(targetPath) {
			http.Error(w, "absolute path required", http.StatusBadRequest)
			return
		}

		bodyBytes, ok := readRequestBody(w, r, 4*1024*1024)
		if !ok {
			return
		}
		msg, err := performFSOp(op, targetPath, name, bodyBytes)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		_ = syncFilesystemMD(fsFile)
		markFingerprintCurrent()
		w.Header().Set("X-TalkDOM-Trigger", refreshTrigger)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(msg))
	})

	// Serve filesystem.md and embedded/static assets without caching
	fileServer := http.FileServer(http.FS(frontendFiles))
	desktopIndex, _ := frontendFiles.ReadFile("index.html")
	if staticDir != "" {
		fileServer = http.FileServer(http.Dir(staticDir))
		if b, err := os.ReadFile(filepath.Join(staticDir, "index.html")); err == nil {
			desktopIndex = b
		}
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/filesystem.md" {
			serveNoCacheFile(w, r, fsFile, "text/markdown; charset=utf-8")
			return
		}
		fileServer.ServeHTTP(w, r)
	})

	return authGateMiddleware(mux, loginHTML, desktopIndex)
}

func performFSOp(op, targetPath, name string, body []byte) (string, error) {
	validateLeaf := func(n string) error {
		if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `/\`) {
			return fmt.Errorf("invalid name %q", n)
		}
		return nil
	}

	switch op {
	case "mkdir":
		if err := validateLeaf(name); err != nil {
			return "", err
		}
		dst := filepath.Join(targetPath, name)
		watchDir(targetPath)
		if err := os.Mkdir(dst, 0755); err != nil {
			return "", err
		}
		return "Created drawer " + name, nil

	case "touch":
		if err := validateLeaf(name); err != nil {
			return "", err
		}
		dst := filepath.Join(targetPath, name)
		watchDir(targetPath)
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return "", err
		}
		_ = f.Close()
		return "Created file " + name, nil

	case "write":
		watchDir(filepath.Dir(targetPath))
		if err := writeRegularFile(targetPath, body); err != nil {
			return "", err
		}
		return fmt.Sprintf("Saved %s (%d bytes)", filepath.Base(targetPath), len(body)), nil

	case "rename":
		if err := validateLeaf(name); err != nil {
			return "", err
		}
		if targetPath == "/" {
			return "", fmt.Errorf("cannot rename root")
		}
		parent := filepath.Dir(targetPath)
		watchDir(parent)
		dst := filepath.Join(parent, name)
		if _, err := os.Lstat(dst); err == nil {
			return "", fmt.Errorf("%q already exists", name)
		}
		if err := os.Rename(targetPath, dst); err != nil {
			return "", err
		}
		return "Renamed to " + name, nil

	case "copy":
		parent := filepath.Dir(targetPath)
		watchDir(parent)
		base := filepath.Base(targetPath)
		dst := filepath.Join(parent, "Copy_of_"+base)
		for i := 2; fileExists(dst); i++ {
			dst = filepath.Join(parent, fmt.Sprintf("Copy_%d_of_%s", i, base))
		}
		if err := copyRecursive(targetPath, dst); err != nil {
			return "", err
		}
		return "Duplicated as " + filepath.Base(dst), nil

	case "delete":
		if targetPath == "/" {
			return "", fmt.Errorf("refusing to delete root")
		}
		if u, err := user.Current(); err == nil && targetPath == u.HomeDir {
			return "", fmt.Errorf("refusing to delete user home drawer")
		}
		watchDir(filepath.Dir(targetPath))
		if err := os.RemoveAll(targetPath); err != nil {
			return "", err
		}
		return "Deleted " + filepath.Base(targetPath), nil

	default:
		return "", fmt.Errorf("unknown operation %q", op)
	}
}

func copyRecursive(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	if info.IsDir() {
		if err := os.Mkdir(dst, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyRecursive(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := openRegularFile(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func getShellCwd(id string) string {
	shellMu.Lock()
	defer shellMu.Unlock()
	if c, ok := shellCwd[id]; ok && c != "" {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home, _ = os.Getwd()
	}
	shellCwd[id] = home
	return home
}

func setShellCwd(id, cwd string) {
	if cwd == "" {
		return
	}
	shellMu.Lock()
	shellCwd[id] = cwd
	shellMu.Unlock()
}

func formatPrompt(cwd string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if u, err := user.Current(); err == nil && u.Username != "" {
			if cwd == home {
				return fmt.Sprintf("1.%s:>", u.Username)
			}
			if strings.HasPrefix(cwd, home+string(os.PathSeparator)) {
				rel := filepath.ToSlash(strings.TrimPrefix(cwd, home+string(os.PathSeparator)))
				return fmt.Sprintf("1.%s:%s>", u.Username, rel)
			}
		}
	}
	return fmt.Sprintf("1.%s>", cwd)
}

func userShellBinary() string {
	if fe, err := ensureLocalFish(projectRoot); err == nil && fe.BinaryPath != "" {
		return fe.BinaryPath
	}
	return "fish"
}

func watchDir(dir string) {
	if dir == "" {
		return
	}
	watchMu.Lock()
	watchedDirs[filepath.Clean(dir)] = true
	watchMu.Unlock()
}

func computeWatchFingerprint() string {
	watchMu.Lock()
	dirs := make([]string, 0, len(watchedDirs))
	for d := range watchedDirs {
		dirs = append(dirs, d)
	}
	watchMu.Unlock()
	sort.Strings(dirs)

	var b strings.Builder
	for _, d := range dirs {
		st, err := os.Stat(d)
		if err != nil {
			b.WriteString(d + ":missing;")
			continue
		}
		b.WriteString(fmt.Sprintf("%s:%d:%d;", d, st.ModTime().UnixNano(), st.Size()))
	}
	// Also include mounted volume count so plugging/unplugging drives reflects automatically
	for _, dr := range detectSystemDrives() {
		b.WriteString(dr.Mount + "|")
	}
	return b.String()
}

func checkExternalChanges() bool {
	cur := computeWatchFingerprint()
	watchMu.Lock()
	defer watchMu.Unlock()
	if lastWatchHash == "" {
		lastWatchHash = cur
		return false
	}
	if cur != lastWatchHash {
		lastWatchHash = cur
		return true
	}
	return false
}

func markFingerprintCurrent() {
	cur := computeWatchFingerprint()
	watchMu.Lock()
	lastWatchHash = cur
	watchMu.Unlock()
}

func serveNoCacheFile(w http.ResponseWriter, r *http.Request, path, ctype string) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, path)
}

func syncFilesystemMD(destPath string) error {
	fsMu.Lock()
	defer fsMu.Unlock()

	drives := detectSystemDrives()
	userDrawer := detectUserDrawer()

	var b strings.Builder
	host, _ := os.Hostname()
	if host == "" {
		host = runtime.GOOS
	}

	freeMem, usedMem, _ := readSystemMemoryBytes()
	b.WriteString("# Amiga Webbench 3.1 Filesystem\n\n")
	b.WriteString(fmt.Sprintf("- release: Webbench 3.1 (%s)\n", sanitizeLine(host)))
	b.WriteString("- kickstart: 40.68\n")
	b.WriteString("- webbench: 40.42\n")
	b.WriteString(fmt.Sprintf("- free_mem: %s\n", formatComma(freeMem)))
	b.WriteString(fmt.Sprintf("- used_mem: %s\n\n", formatComma(usedMem)))

	// 1. System drives on the desktop
	for _, d := range drives {
		watchDir(d.Mount)
		writeRootVolume(&b, d)
	}

	// 2. Current user drawer on the desktop
	if userDrawer != nil {
		watchDir(userDrawer.Mount)
		writeRootVolume(&b, *userDrawer)
	}

	// 3. Registered Webbench UI SDK Applications drawer on the desktop
	appRegistry.WriteFilesystemDrawer(&b, "/api/apps")

	// 4. Workbench 3.1 Prefs drawer on the desktop
	writePrefsFilesystemDrawer(prefsRegistry, &b, "/api/prefs")

	return writeMetadataFile(destPath, []byte(b.String()), 0600)
}

func readMemoryBarLine(ownerToken string) string {
	freeB, usedB, totalB := readSystemMemoryBytes()
	sh := activeShellLabel(ownerToken)
	if totalB > 0 {
		return fmt.Sprintf("Webbench 3.1 [%s]   %s free mem   %s in use", sh, formatComma(freeB), formatComma(usedB))
	}
	return "Webbench 3.1   Memory unavailable"
}

func activeShellLabel(ownerToken string) string {
	if ownerToken == "" {
		return "fish"
	}
	ptySessionsMu.Lock()
	defer ptySessionsMu.Unlock()
	for _, s := range ptySessions {
		if s.OwnerToken != ownerToken {
			continue
		}
		s.mu.Lock()
		alive, sh, fg := s.alive, s.shellName, s.fgComm
		s.mu.Unlock()
		if alive {
			if fg != "" && fg != sh {
				return sh + " -> " + fg
			}
			if sh != "" {
				return sh
			}
		}
	}
	return "fish"
}

func sampleSystemMemoryBytes() (freeBytes, usedBytes, totalBytes int64) {
	// 1. Linux / NixOS: /proc/meminfo
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		var totalKB, availKB, freeKB, buffersKB, cachedKB int64
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				val, _ := strconv.ParseInt(fields[1], 10, 64)
				switch fields[0] {
				case "MemTotal:":
					totalKB = val
				case "MemAvailable:":
					availKB = val
				case "MemFree:":
					freeKB = val
				case "Buffers:":
					buffersKB = val
				case "Cached:":
					cachedKB = val
				}
			}
		}
		if totalKB > 0 {
			if availKB == 0 {
				availKB = freeKB + buffersKB + cachedKB
			}
			total := totalKB * 1024
			avail := availKB * 1024
			return avail, max64(0, total-avail), total
		}
	}

	// 2. macOS / Darwin: sysctl hw.memsize + vm_stat
	if runtime.GOOS == "darwin" {
		if out, err := hostCommandOutput("sysctl", "-n", "hw.memsize"); err == nil {
			totalBytes, _ = strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		}
		if out, err := hostCommandOutput("vm_stat"); err == nil && totalBytes > 0 {
			text := string(out)
			pageSize := int64(4096)
			if m := pageSizeRe.FindStringSubmatch(text); len(m) == 2 {
				if p, err := strconv.ParseInt(m[1], 10, 64); err == nil && p > 0 {
					pageSize = p
				}
			}
			var freeP, inactiveP, specP, purgeP int64
			for _, line := range strings.Split(text, "\n") {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) != 2 {
					continue
				}
				key := strings.TrimSpace(parts[0])
				valStr := strings.TrimSuffix(strings.TrimSpace(parts[1]), ".")
				val, _ := strconv.ParseInt(valStr, 10, 64)
				switch key {
				case "Pages free":
					freeP = val
				case "Pages inactive":
					inactiveP = val
				case "Pages speculative":
					specP = val
				case "Pages purgeable":
					purgeP = val
				}
			}
			avail := (freeP + inactiveP + specP + purgeP) * pageSize
			if avail > totalBytes {
				avail = freeP * pageSize
			}
			return avail, max64(0, totalBytes-avail), totalBytes
		}
	}

	// Fallback: Go runtime stats
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.Sys - ms.Alloc), int64(ms.Alloc), int64(ms.Sys)
}

func writeRootVolume(b *strings.Builder, d Drive) {
	kind := "Drive"
	if d.IsDrawer {
		kind = "Drawer"
	}
	b.WriteString(fmt.Sprintf("## %s: %s\n", kind, sanitizeHeading(d.Name)))
	b.WriteString(fmt.Sprintf("- device: %s\n", sanitizeLine(d.Device)))
	b.WriteString(fmt.Sprintf("- icon: %s\n", d.Icon))
	b.WriteString(fmt.Sprintf("- capacity: %dK\n", d.CapacityK))
	b.WriteString(fmt.Sprintf("- used: %dK\n", d.UsedK))
	b.WriteString("- flags: ----rwed\n")
	b.WriteString(fmt.Sprintf("- realpath: %s\n", d.Mount))
	b.WriteString(fmt.Sprintf("- dirurl: /api/dir?path=%s\n", url.QueryEscape(d.Mount)))
	if d.Comment != "" {
		b.WriteString(fmt.Sprintf("- comment: %s\n", sanitizeLine(d.Comment)))
	}
	b.WriteString("\n")
	writeDirEntries(b, d.Mount, 3)
}

func writeDirEntries(b *strings.Builder, dirPath string, level int) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return
	}

	type item struct {
		entry os.DirEntry
		info  os.FileInfo
		isDir bool
	}
	var list []item
	for _, e := range entries {
		name := e.Name()
		if !showDots.Load() && strings.HasPrefix(name, ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(dirPath, name)); err == nil {
				isDir = st.IsDir()
				info = st
			}
		}
		list = append(list, item{entry: e, info: info, isDir: isDir})
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].isDir != list[j].isDir {
			return list[i].isDir
		}
		return strings.ToLower(list[i].entry.Name()) < strings.ToLower(list[j].entry.Name())
	})

	if len(list) > 200 {
		list = list[:200]
	}

	hashes := strings.Repeat("#", level)
	for _, it := range list {
		name := sanitizeHeading(it.entry.Name())
		full := filepath.Join(dirPath, it.entry.Name())
		flags := modeToAmigaFlags(it.info.Mode())
		date := it.info.ModTime().Format("02-Jan-06 15:04:05")

		if it.isDir {
			icon := "drawer"
			if strings.EqualFold(name, "Trash") || strings.EqualFold(name, "Trashcan") {
				icon = "trash"
			}
			b.WriteString(fmt.Sprintf("%s Folder: %s\n", hashes, name))
			b.WriteString(fmt.Sprintf("- icon: %s\n", icon))
			b.WriteString(fmt.Sprintf("- flags: %s\n", flags))
			b.WriteString(fmt.Sprintf("- date: %s\n", date))
			b.WriteString(fmt.Sprintf("- realpath: %s\n", full))
			b.WriteString(fmt.Sprintf("- dirurl: /api/dir?path=%s\n\n", url.QueryEscape(full)))
		} else {
			b.WriteString(fmt.Sprintf("%s File: %s\n", hashes, name))
			b.WriteString(fmt.Sprintf("- icon: %s\n", classifyFileIcon(name, it.info.Mode())))
			b.WriteString(fmt.Sprintf("- size: %d\n", it.info.Size()))
			b.WriteString(fmt.Sprintf("- flags: %s\n", flags))
			b.WriteString(fmt.Sprintf("- date: %s\n", date))
			b.WriteString(fmt.Sprintf("- realpath: %s\n", full))
			b.WriteString(fmt.Sprintf("- url: /api/file?path=%s\n\n", url.QueryEscape(full)))
		}
	}
}

func detectUserDrawer() *Drive {
	var uname, home string
	authUserMu.RLock()
	au := authenticatedUsr
	authUserMu.RUnlock()

	if au != nil {
		uname = au.Username
		home = au.HomeDir
	} else if u, err := user.Current(); err == nil {
		uname = u.Username
		home = u.HomeDir
	}
	if idx := strings.LastIndex(uname, `\`); idx >= 0 {
		uname = uname[idx+1:]
	}
	if uname == "" {
		uname = os.Getenv("USER")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return nil
	}
	if uname == "" {
		uname = filepath.Base(home)
	}
	capK, usedK := statMountUsage(home)
	return &Drive{
		Name:      uname,
		Device:    "HOME:",
		Mount:     home,
		Icon:      "drawer",
		CapacityK: capK,
		UsedK:     usedK,
		IsDrawer:  true,
		Comment:   fmt.Sprintf("User home drawer (%s)", home),
	}
}

func sampleSystemDrives() []Drive {
	out, _ := hostCommandOutput("df", "-kP")
	lines := strings.Split(string(out), "\n")

	var drives []Drive
	seenMount := map[string]bool{}
	isNixOS := fileExists("/etc/NIXOS")

	for len(lines) > 0 && !strings.HasPrefix(lines[0], "Filesystem") {
		lines = lines[1:]
	}
	if len(lines) > 0 {
		lines = lines[1:]
	}

	for _, raw := range lines {
		m := dfLineRe.FindStringSubmatch(strings.TrimSpace(raw))
		if m == nil {
			continue
		}
		dev := strings.TrimSpace(m[1])
		totalK, _ := strconv.ParseInt(m[2], 10, 64)
		availK, _ := strconv.ParseInt(m[4], 10, 64)
		mount := strings.TrimSpace(m[5])
		if totalK <= 0 || seenMount[mount] {
			continue
		}
		usedK := totalK - availK
		if usedK < 0 {
			usedK, _ = strconv.ParseInt(m[3], 10, 64)
		}

		name, icon, keep := classifyMount(dev, mount, totalK, isNixOS)
		if !keep {
			continue
		}
		seenMount[mount] = true
		drives = append(drives, Drive{
			Name:      uniqueDriveName(drives, name),
			Device:    shortDevice(dev, len(drives)),
			Mount:     mount,
			Icon:      icon,
			CapacityK: totalK,
			UsedK:     usedK,
			Comment:   fmt.Sprintf("%s mounted on %s", dev, mount),
		})
	}

	if len(drives) == 0 {
		drives = append(drives, Drive{
			Name:      "System",
			Device:    "DH0:",
			Mount:     "/",
			Icon:      "hdd",
			CapacityK: 1048576,
			UsedK:     524288,
			Comment:   "Root filesystem",
		})
	}
	return drives
}

func classifyMount(dev, mount string, totalK int64, isNixOS bool) (name, icon string, keep bool) {
	if runtime.GOOS == "darwin" {
		if mount == "/" {
			return "System", "hdd", true
		}
		if strings.HasPrefix(mount, "/Volumes/") {
			vol := filepath.Base(mount)
			if vol == "Recovery" || strings.HasPrefix(vol, ".") || strings.HasPrefix(vol, "com.apple.") {
				return "", "", false
			}
			if totalK <= 4*1024*1024 {
				return vol, "disk", true
			}
			return vol, "hdd", true
		}
		return "", "", false
	}

	pseudo := []string{"/proc", "/sys", "/dev", "/run/credentials", "/run/user", "/var/lib/docker", "/var/lib/containers", "/snap/"}
	for _, p := range pseudo {
		if mount == p || strings.HasPrefix(mount, p+"/") || strings.HasPrefix(mount, p) {
			return "", "", false
		}
	}
	if mount == "/nix/store" {
		return "", "", false
	}
	if dev == "tmpfs" || dev == "ramfs" {
		if mount == "/tmp" {
			return "Ram Disk", "ram", true
		}
		return "", "", false
	}
	if !strings.HasPrefix(dev, "/dev/") && dev != "zfs" && !strings.Contains(dev, ":") {
		if mount != "/" && mount != "/nix" && mount != "/home" && mount != "/boot" {
			return "", "", false
		}
	}

	switch mount {
	case "/":
		if isNixOS {
			return "NixOS", "hdd", true
		}
		return "System", "hdd", true
	case "/boot", "/boot/efi", "/efi":
		return "Boot", "disk", true
	case "/nix":
		return "Nix", "hdd", true
	case "/home":
		return "Home", "hdd", true
	default:
		if strings.HasPrefix(mount, "/mnt/") || strings.HasPrefix(mount, "/media/") || strings.HasPrefix(mount, "/run/media/") {
			ic := "hdd"
			if totalK <= 8*1024*1024 {
				ic = "disk"
			}
			return filepath.Base(mount), ic, true
		}
		if strings.HasPrefix(dev, "/dev/") {
			return filepath.Base(mount), "hdd", true
		}
	}
	return "", "", false
}

func statMountUsage(path string) (int64, int64) {
	out, _ := hostCommandOutput("df", "-kP", path)
	lines := strings.Split(string(out), "\n")
	if len(lines) >= 2 {
		if m := dfLineRe.FindStringSubmatch(strings.TrimSpace(lines[1])); m != nil {
			tot, _ := strconv.ParseInt(m[2], 10, 64)
			avail, _ := strconv.ParseInt(m[4], 10, 64)
			if tot > 0 && tot >= avail {
				return tot, tot - avail
			}
		}
	}
	return 1048576, 262144
}

func readFilePreview(path string, maxBytes int64) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "(Directory)", nil
	}
	f, err := openRegularFile(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	limit := info.Size()
	truncated := false
	if limit > maxBytes {
		limit = maxBytes
		truncated = true
	}
	buf := make([]byte, limit)
	n, _ := f.Read(buf)
	buf = buf[:n]

	sample := buf
	if len(sample) > 512 {
		sample = sample[:512]
	}
	if bytes.IndexByte(sample, 0) >= 0 || !utf8.Valid(sample) {
		dumpLen := len(buf)
		if dumpLen > 512 {
			dumpLen = 512
		}
		return fmt.Sprintf("[Binary file: %s (%d bytes) - First %d bytes hex dump]\n\n%s",
			filepath.Base(path), info.Size(), dumpLen, hex.Dump(buf[:dumpLen])), nil
	}

	text := string(buf)
	if truncated {
		text += fmt.Sprintf("\n\n--- [Truncated at %d KB of %d bytes total] ---\n", maxBytes/1024, info.Size())
	}
	return text, nil
}

func classifyFileIcon(name string, mode os.FileMode) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".sh", ".bash", ".zsh", ".fish", ".nix", ".py", ".rb", ".pl", ".lua", ".go", ".rs", ".js", ".ts":
		return "script"
	case ".conf", ".cfg", ".ini", ".toml", ".yaml", ".yml", ".json", ".plist":
		return "prefs"
	case ".app", ".bin", ".run":
		return "tool"
	}
	if mode&0111 != 0 {
		return "tool"
	}
	return "doc"
}

func modeToAmigaFlags(m os.FileMode) string {
	s := "-"
	if m&0111 != 0 {
		s = "s"
	}
	r, w, e, d := "-", "-", "-", "-"
	if m&0400 != 0 {
		r = "r"
	}
	if m&0200 != 0 {
		w = "w"
		d = "d"
	}
	if m&0100 != 0 {
		e = "e"
	}
	return fmt.Sprintf("-%s--%s%s%s%s", s, r, w, e, d)
}

func shortDevice(dev string, idx int) string {
	base := filepath.Base(dev)
	if base != "" && base != "." && base != "/" && len(base) <= 12 {
		return base + ":"
	}
	return fmt.Sprintf("DH%d:", idx)
}

func uniqueDriveName(existing []Drive, candidate string) string {
	clean := sanitizeHeading(candidate)
	if clean == "" {
		clean = "Volume"
	}
	name := clean
	for n := 2; ; n++ {
		conflict := false
		for _, d := range existing {
			if strings.EqualFold(d.Name, name) {
				conflict = true
				break
			}
		}
		if !conflict {
			return name
		}
		name = fmt.Sprintf("%s %d", clean, n)
	}
}

func sanitizeHeading(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "/", "-")
	return strings.TrimSpace(s)
}

func sanitizeLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func formatComma(n int64) string {
	str := strconv.FormatInt(n, 10)
	if len(str) <= 3 {
		return str
	}
	var out []byte
	rem := len(str) % 3
	if rem > 0 {
		out = append(out, str[:rem]...)
		if len(str) > rem {
			out = append(out, ',')
		}
	}
	for i := rem; i < len(str); i += 3 {
		out = append(out, str[i:i+3]...)
		if i+3 < len(str) {
			out = append(out, ',')
		}
	}
	return string(out)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
