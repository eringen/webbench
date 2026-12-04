package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"webbench/pkg/wbui"
)

type browserPaths struct {
	Root         string
	ConfigDir    string
	DataDir      string
	CacheDir     string
	SettingsFile string
	CookiesFile  string
	StateFile    string
}

type browserSettings struct {
	Homepage          string `json:"homepage"`
	UserAgent         string `json:"userAgent"`
	AllowJS           bool   `json:"allowJS"`
	LoadImages        bool   `json:"loadImages"`
	AllowLocalNetwork bool   `json:"allowLocalNetwork"`
	InsecureTLS       bool   `json:"insecureTLS"`
}

type browserState struct {
	LastURL string   `json:"lastUrl"`
	History []string `json:"history,omitempty"`
}

type storedCookie struct {
	Domain   string    `json:"domain"`
	Path     string    `json:"path"`
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Secure   bool      `json:"secure,omitempty"`
	HttpOnly bool      `json:"httpOnly,omitempty"`
	Expires  time.Time `json:"expires,omitempty"`
	HostOnly bool      `json:"hostOnly,omitempty"`
}

type proxyTokenEntry struct {
	OwnerToken string
	OwnerUID   string
}

var (
	browserDataMu      sync.Mutex
	proxyTokensMu      sync.RWMutex
	proxyTokens        = map[string]proxyTokenEntry{} // proxyTok -> owner session
	ownerProxyTok      = map[string]string{}          // ownerToken -> proxyTok
	webbenchListenPort int

	cssURLRe = regexp.MustCompile(`(?i)url\(\s*(['"]?)([^)'"]+)['"]?\s*\)`)
)

func isBlockedUpstreamIP(ip net.IP, port int, allowLocalNet bool) (bool, string) {
	if ip == nil {
		return true, "invalid IP address"
	}
	if ip.IsUnspecified() || ip.IsMulticast() {
		return true, "unspecified or multicast IP blocked"
	}
	// Always block link-local / cloud metadata (169.254.0.0/16, fe80::/10)
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true, "link-local / metadata IP blocked"
	}
	// Always block Webbench's own loopback listener port even when LAN browsing is enabled
	if ip.IsLoopback() && webbenchListenPort > 0 && port == webbenchListenPort {
		return true, "access to Webbench server itself is blocked"
	}
	if !allowLocalNet {
		if ip.IsLoopback() {
			return true, "loopback access blocked (enable 'Allow Local/LAN Network' in WBBrowser Settings if needed)"
		}
		if ip.IsPrivate() {
			return true, "private LAN access blocked (enable 'Allow Local/LAN Network' in WBBrowser Settings if needed)"
		}
	}
	return false, ""
}

func isolatedProxyDialContext(allowLocalNet bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		port, _ := strconv.Atoi(portStr)
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no IP addresses found for %s", host)
		}
		for _, ipAddr := range ips {
			if blocked, reason := isBlockedUpstreamIP(ipAddr.IP, port, allowLocalNet); blocked {
				return nil, fmt.Errorf("blocked %s (%s): %s", host, ipAddr.IP.String(), reason)
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), portStr))
	}
}

func projectBrowserPaths(root string) browserPaths {
	base := filepath.Join(root, "browser")
	return browserPaths{
		Root:         base,
		ConfigDir:    filepath.Join(base, "config"),
		DataDir:      filepath.Join(base, "data"),
		CacheDir:     filepath.Join(base, "cache"),
		SettingsFile: filepath.Join(base, "config", "settings.json"),
		CookiesFile:  filepath.Join(base, "data", "cookies.json"),
		StateFile:    filepath.Join(base, "data", "state.json"),
	}
}

func defaultBrowserSettings() browserSettings {
	return browserSettings{
		Homepage:    "https://example.com",
		UserAgent:   "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) WBBrowser/3.1 Safari/537.36",
		AllowJS:     true,
		LoadImages:  true,
		InsecureTLS: false,
	}
}

func ensureBrowserStorage(root string) (browserPaths, error) {
	p := projectBrowserPaths(root)
	for _, d := range []string{p.ConfigDir, p.DataDir, p.CacheDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return p, err
		}
	}
	if !fileExists(p.SettingsFile) {
		b, _ := json.MarshalIndent(defaultBrowserSettings(), "", "  ")
		_ = os.WriteFile(p.SettingsFile, append(b, '\n'), 0644)
	}
	return p, nil
}

func loadBrowserSettings(root string) browserSettings {
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	p, _ := ensureBrowserStorage(root)
	cfg := defaultBrowserSettings()
	if data, err := os.ReadFile(p.SettingsFile); err == nil {
		_ = json.Unmarshal(data, &cfg)
	}
	if strings.TrimSpace(cfg.Homepage) == "" {
		cfg.Homepage = "https://example.com"
	}
	if strings.TrimSpace(cfg.UserAgent) == "" {
		cfg.UserAgent = defaultBrowserSettings().UserAgent
	}
	return cfg
}

func saveBrowserSettings(root string, cfg browserSettings) error {
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	p, err := ensureBrowserStorage(root)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Homepage) == "" {
		cfg.Homepage = "https://example.com"
	}
	if strings.TrimSpace(cfg.UserAgent) == "" {
		cfg.UserAgent = defaultBrowserSettings().UserAgent
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p.SettingsFile, append(b, '\n'), 0644)
}

func loadBrowserState(root string) browserState {
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	p, _ := ensureBrowserStorage(root)
	var st browserState
	if data, err := os.ReadFile(p.StateFile); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func saveBrowserState(root string, st browserState) {
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	p, err := ensureBrowserStorage(root)
	if err != nil {
		return
	}
	if len(st.History) > 50 {
		st.History = st.History[len(st.History)-50:]
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	_ = os.WriteFile(p.StateFile, append(b, '\n'), 0644)
}

func clearBrowserDataAndCache(root string) error {
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	p := projectBrowserPaths(root)
	_ = os.Remove(p.CookiesFile)
	_ = os.Remove(p.StateFile)
	_ = os.RemoveAll(p.CacheDir)
	_, err := ensureBrowserStorage(root)
	return err
}

// ---------- Isolated Server-Side Cookie Jar (./browser/data/cookies.json) ----------

func loadStoredCookiesLocked(root string) []storedCookie {
	p, _ := ensureBrowserStorage(root)
	data, err := os.ReadFile(p.CookiesFile)
	if err != nil {
		return nil
	}
	var all []storedCookie
	if json.Unmarshal(data, &all) != nil {
		return nil
	}
	now := time.Now()
	var live []storedCookie
	for _, c := range all {
		if !c.Expires.IsZero() && c.Expires.Before(now) {
			continue
		}
		live = append(live, c)
	}
	return live
}

func saveStoredCookiesLocked(root string, cookies []storedCookie) {
	p, err := ensureBrowserStorage(root)
	if err != nil {
		return
	}
	b, _ := json.MarshalIndent(cookies, "", "  ")
	_ = os.WriteFile(p.CookiesFile, append(b, '\n'), 0600)
}

func cookieMatchesURL(c storedCookie, u *url.URL) bool {
	if c.Secure && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	dom := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
	if c.HostOnly {
		if host != dom {
			return false
		}
	} else {
		if host != dom && !strings.HasSuffix(host, "."+dom) {
			return false
		}
	}
	reqPath := u.Path
	if reqPath == "" {
		reqPath = "/"
	}
	cPath := c.Path
	if cPath == "" {
		cPath = "/"
	}
	return strings.HasPrefix(reqPath, cPath)
}

func cookiesForUpstreamURL(root string, u *url.URL) []*http.Cookie {
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	all := loadStoredCookiesLocked(root)
	var out []*http.Cookie
	for _, c := range all {
		if cookieMatchesURL(c, u) {
			out = append(out, &http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	return out
}

func storeUpstreamCookies(root string, u *url.URL, incoming []*http.Cookie) {
	if len(incoming) == 0 {
		return
	}
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	all := loadStoredCookiesLocked(root)
	now := time.Now()
	reqHost := strings.ToLower(u.Hostname())

	for _, ic := range incoming {
		if ic.Name == "" {
			continue
		}
		dom := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ic.Domain), "."))
		hostOnly := false
		if dom == "" {
			dom = reqHost
			hostOnly = true
		} else if reqHost != dom && !strings.HasSuffix(reqHost, "."+dom) {
			// Reject cross-domain cookie setting
			continue
		}
		cPath := ic.Path
		if cPath == "" || !strings.HasPrefix(cPath, "/") {
			cPath = "/"
		}
		var exp time.Time
		if ic.MaxAge < 0 {
			exp = now.Add(-time.Hour)
		} else if ic.MaxAge > 0 {
			exp = now.Add(time.Duration(ic.MaxAge) * time.Second)
		} else if !ic.Expires.IsZero() {
			exp = ic.Expires
		}

		// Replace existing cookie with same (domain, path, name)
		filtered := all[:0]
		for _, old := range all {
			if old.Domain == dom && old.Path == cPath && old.Name == ic.Name {
				continue
			}
			filtered = append(filtered, old)
		}
		all = filtered
		if exp.IsZero() || exp.After(now) {
			all = append(all, storedCookie{
				Domain:   dom,
				Path:     cPath,
				Name:     ic.Name,
				Value:    ic.Value,
				Secure:   ic.Secure,
				HttpOnly: ic.HttpOnly,
				Expires:  exp,
				HostOnly: hostOnly,
			})
		}
	}
	saveStoredCookiesLocked(root, all)
}

func countStoredCookies(root string) int {
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	return len(loadStoredCookiesLocked(root))
}

// ---------- Per-Session Opaque Proxy Tokens (Zero User-Browser Cookie Exposure) ----------

func getOrCreateProxyToken(auth *AuthSession) string {
	if auth == nil || auth.Token == "" {
		return ""
	}
	proxyTokensMu.Lock()
	defer proxyTokensMu.Unlock()
	if tok, ok := ownerProxyTok[auth.Token]; ok {
		return tok
	}
	tok, err := randomHexToken(32)
	if err != nil {
		return ""
	}
	ownerProxyTok[auth.Token] = tok
	proxyTokens[tok] = proxyTokenEntry{OwnerToken: auth.Token, OwnerUID: auth.UID}
	return tok
}

func lookupProxyToken(tok string) (proxyTokenEntry, bool) {
	proxyTokensMu.RLock()
	entry, ok := proxyTokens[tok]
	proxyTokensMu.RUnlock()
	if !ok || !isSessionValid(entry.OwnerToken) || entry.OwnerUID != strconv.Itoa(os.Geteuid()) {
		return proxyTokenEntry{}, false
	}
	return entry, true
}

func closeBrowserSessionsForOwner(ownerToken string) {
	if ownerToken == "" {
		return
	}
	proxyTokensMu.Lock()
	if tok, ok := ownerProxyTok[ownerToken]; ok {
		delete(proxyTokens, tok)
		delete(ownerProxyTok, ownerToken)
	}
	proxyTokensMu.Unlock()
}

// ---------- URL Normalization & HTML/CSS Rewriting ----------

func normalizeBrowserURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return raw
	}
	if strings.Contains(raw, "://") || strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "file:") || strings.HasPrefix(lower, "about:") {
		return ""
	}
	if strings.HasPrefix(lower, "localhost") || strings.HasPrefix(lower, "127.") || strings.HasPrefix(lower, "[::1]") {
		return "http://" + raw
	}
	return "https://" + raw
}

func proxyLinkFor(proxyPrefix string, base *url.URL, rawRef string) string {
	trimmed := strings.TrimSpace(rawRef)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return rawRef
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") || strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "blob:") {
		return rawRef
	}
	if strings.HasPrefix(trimmed, proxyPrefix) {
		return rawRef
	}
	ref, err := url.Parse(trimmed)
	if err != nil {
		return rawRef
	}
	resolved := base.ResolveReference(ref)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return rawRef
	}
	return proxyPrefix + "?u=" + url.QueryEscape(resolved.String())
}

func rewriteCSS(css string, proxyPrefix string, base *url.URL) string {
	return cssURLRe.ReplaceAllStringFunc(css, func(match string) string {
		sub := cssURLRe.FindStringSubmatch(match)
		if len(sub) < 3 {
			return match
		}
		quote, target := sub[1], sub[2]
		return "url(" + quote + proxyLinkFor(proxyPrefix, base, target) + quote + ")"
	})
}

func rewriteSrcset(val, proxyPrefix string, base *url.URL) string {
	parts := strings.Split(val, ",")
	for i, part := range parts {
		fields := strings.Fields(strings.TrimSpace(part))
		if len(fields) >= 1 {
			fields[0] = proxyLinkFor(proxyPrefix, base, fields[0])
			parts[i] = strings.Join(fields, " ")
		}
	}
	return strings.Join(parts, ", ")
}

func buildIsolationShim(proxyPrefix, currentURL string) string {
	pJSON, _ := json.Marshal(proxyPrefix)
	uJSON, _ := json.Marshal(currentURL)
	return fmt.Sprintf(`<script>(function(){
var P=%s,B=%s;
function rw(u){try{if(!u||typeof u!=='string')return u;if(u.indexOf(P)===0||/^(data:|blob:|javascript:|mailto:|#)/i.test(u))return u;var abs=new URL(u,B).href;if(!/^https?:/i.test(abs))return u;return P+'?u='+encodeURIComponent(abs);}catch(e){return u;}}
var mem=function(){var d=Object.create(null);return{getItem:function(k){return k in d?d[k]:null;},setItem:function(k,v){d[String(k)]=String(v);},removeItem:function(k){delete d[k];},clear:function(){d=Object.create(null);},key:function(i){return Object.keys(d)[i]||null;},get length(){return Object.keys(d).length;}};};
try{Object.defineProperty(window,'localStorage',{value:mem(),configurable:true});}catch(e){}
try{Object.defineProperty(window,'sessionStorage',{value:mem(),configurable:true});}catch(e){}
if(window.fetch){var origFetch=window.fetch;window.fetch=function(input,init){try{if(typeof input==='string')input=rw(input);else if(input&&input.url)input=new Request(rw(input.url),input);}catch(e){}return origFetch.call(this,input,init);};}
if(window.XMLHttpRequest){var origOpen=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(m,u){var a=[].slice.call(arguments);a[1]=rw(u);return origOpen.apply(this,a);};}
function notify(){try{window.parent.postMessage({type:'wb-proxy-nav',url:B,title:document.title||''},'*');}catch(e){}}
if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',notify);else notify();
})();</script>`, string(pJSON), string(uJSON))
}

func rewriteHTMLDocument(raw []byte, proxyPrefix string, base *url.URL, cfg browserSettings) []byte {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return raw
	}
	var headNode *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			if tag == "head" && headNode == nil {
				headNode = n
			}
			// Strip upstream CSP meta tags & base tags that break proxy URLs
			if tag == "meta" {
				for _, a := range n.Attr {
					if strings.EqualFold(a.Key, "http-equiv") && strings.EqualFold(a.Val, "content-security-policy") {
						n.Attr = nil
					}
				}
			}
			if tag == "base" {
				n.Attr = nil
			}
			// Optionally strip scripts or images per isolated browser settings
			if tag == "script" && !cfg.AllowJS {
				n.Attr = nil
				n.FirstChild = nil
				n.LastChild = nil
				return
			}
			if tag == "img" && !cfg.LoadImages {
				n.Attr = nil
				return
			}
			for i := range n.Attr {
				k := strings.ToLower(n.Attr[i].Key)
				switch k {
				case "href", "src", "action", "poster", "data":
					if tag == "a" || tag == "area" || tag == "link" || tag == "img" || tag == "script" || tag == "iframe" || tag == "form" || tag == "source" || tag == "video" || tag == "audio" || tag == "embed" || tag == "object" {
						n.Attr[i].Val = proxyLinkFor(proxyPrefix, base, n.Attr[i].Val)
					}
				case "srcset":
					n.Attr[i].Val = rewriteSrcset(n.Attr[i].Val, proxyPrefix, base)
				case "style":
					n.Attr[i].Val = rewriteCSS(n.Attr[i].Val, proxyPrefix, base)
				case "integrity", "nonce":
					n.Attr[i].Val = ""
				case "target":
					if tag == "a" || tag == "form" {
						n.Attr[i].Val = "_self"
					}
				}
			}
			if tag == "style" && n.FirstChild != nil && n.FirstChild.Type == html.TextNode {
				n.FirstChild.Data = rewriteCSS(n.FirstChild.Data, proxyPrefix, base)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	var out bytes.Buffer
	_ = html.Render(&out, doc)
	rendered := out.String()
	if cfg.AllowJS {
		shim := buildIsolationShim(proxyPrefix, base.String())
		if idx := strings.Index(strings.ToLower(rendered), "<head>"); idx >= 0 {
			rendered = rendered[:idx+6] + shim + rendered[idx+6:]
		} else {
			rendered = shim + rendered
		}
	}
	return []byte(rendered)
}

// ---------- WBBrowser App (100% Statically Linked Pure-Go Host-Network Proxy) ----------

func newProxyBrowserApp() *wbui.App {
	return &wbui.App{
		ID:      "wbbrowser",
		Name:    "WBBrowser",
		Icon:    "tool",
		Width:   980,
		Height:  640,
		Comment: "Isolated host-network proxy browser (100% static Go)",
		Render: func(r *http.Request) wbui.Node {
			id := wbui.NextWindowID()
			auth := sessionFromRequest(r)
			proxyTok := getOrCreateProxyToken(auth)
			cfg := loadBrowserSettings(projectRoot)
			st := loadBrowserState(projectRoot)
			initialURL := normalizeBrowserURL(r.URL.Query().Get("url"))
			if initialURL == "" {
				initialURL = normalizeBrowserURL(st.LastURL)
			}
			if initialURL == "" {
				initialURL = normalizeBrowserURL(cfg.Homepage)
			}
			if initialURL == "" {
				initialURL = "https://example.com"
			}
			sandboxAttr := "allow-forms"
			if cfg.AllowJS {
				sandboxAttr = "allow-scripts allow-forms"
			}
			proxyPrefix := "/api/proxy/" + proxyTok
			initSrc := proxyPrefix + "?u=" + url.QueryEscape(initialURL)

			toolbar := wbui.Raw(fmt.Sprintf(
				`<div class="wb-hbox wb-browser-toolbar">`+
					`<button type="button" class="wb-btn" data-br-act="back" title="Back">&lt;</button>`+
					`<button type="button" class="wb-btn" data-br-act="forward" title="Forward">&gt;</button>`+
					`<button type="button" class="wb-btn" data-br-act="reload" title="Reload">Reload</button>`+
					`<button type="button" class="wb-btn" data-br-act="home" title="Home">Home</button>`+
					`<div class="wb-string-wrap wb-grow"><input class="wb-string" data-br-url value="%s" placeholder="https://..." autocomplete="off"></div>`+
					`<button type="button" class="wb-btn" data-br-act="go">Go</button>`+
					`<button type="button" class="wb-btn" data-br-act="settings">Settings</button>`+
					`<button type="button" class="wb-btn" data-br-act="clear-data">Clear Data</button>`+
					`</div>`,
				htmlEscape(initialURL),
			))
			stage := wbui.Raw(fmt.Sprintf(
				`<div class="wb-browser-stage" data-br-stage>`+
					`<iframe class="wb-proxy-frame" data-br-frame sandbox="%s" referrerpolicy="no-referrer" src="%s" title="WBBrowser Isolated Host Viewport"></iframe>`+
					`</div>`+
					`<div class="wb-browser-settings" data-br-settings hidden></div>`,
				sandboxAttr, htmlEscape(initSrc),
			))
			status := wbui.Raw(fmt.Sprintf(
				`<div class="wb-hbox wb-browser-status">`+
					`<div class="wb-readout wb-grow" data-br-status>Isolated host-network session (%s)</div>`+
					`<div class="wb-readout" data-br-cookies>Cookies: %d</div>`+
					`<div class="wb-readout">Sandbox: Isolated</div>`+
					`</div>`,
				htmlEscape(initialURL), countStoredCookies(projectRoot),
			))
			inner := wbui.VBox(toolbar, stage, status)
			return wbui.Raw(fmt.Sprintf(
				`<div class="wb-browser-root" id="browser-%s" data-browser="%s" data-proxy-prefix="%s" data-init-url="%s" data-home-url="%s">%s</div>`,
				id, id, htmlEscape(proxyPrefix), htmlEscape(initialURL), htmlEscape(cfg.Homepage), inner.Render(),
			))
		},
	}
}

func mountBrowserEndpoints(mux *http.ServeMux) {
	// Isolated Host-Network Proxy endpoint: /api/proxy/<proxyToken>?u=<targetURL>
	mux.HandleFunc("/api/proxy/", func(w http.ResponseWriter, r *http.Request) {
		proxyTok := strings.TrimPrefix(r.URL.Path, "/api/proxy/")
		if proxyTok == "" || strings.Contains(proxyTok, "/") {
			http.Error(w, "invalid proxy token", http.StatusForbidden)
			return
		}
		if _, ok := lookupProxyToken(proxyTok); !ok {
			http.Error(w, "proxy session expired or unauthorized", http.StatusUnauthorized)
			return
		}
		targetRaw := normalizeBrowserURL(r.URL.Query().Get("u"))
		if targetRaw == "" {
			http.Error(w, "valid http:// or https:// URL required", http.StatusBadRequest)
			return
		}
		targetURL, err := url.Parse(targetRaw)
		if err != nil || (targetURL.Scheme != "http" && targetURL.Scheme != "https") {
			http.Error(w, "invalid target URL", http.StatusBadRequest)
			return
		}

		cfg := loadBrowserSettings(projectRoot)
		proxyPrefix := "/api/proxy/" + proxyTok

		transport := &http.Transport{
			Proxy:       http.ProxyFromEnvironment,
			DialContext: isolatedProxyDialContext(cfg.AllowLocalNetwork),
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: cfg.InsecureTLS, //nolint:gosec // user-controlled LAN self-signed cert toggle in ./browser/config/settings.json
			},
		}
		client := &http.Client{
			Transport: transport,
			Timeout:   25 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}

		var bodyReader io.Reader
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			bodyReader = io.LimitReader(r.Body, 8*1024*1024)
		}
		upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL.String(), bodyReader)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		upReq.Header.Set("User-Agent", cfg.UserAgent)
		if ct := r.Header.Get("Content-Type"); ct != "" {
			upReq.Header.Set("Content-Type", ct)
		}
		if acc := r.Header.Get("Accept"); acc != "" {
			upReq.Header.Set("Accept", acc)
		}
		if lang := r.Header.Get("Accept-Language"); lang != "" {
			upReq.Header.Set("Accept-Language", lang)
		}
		// Attach ONLY cookies from Webbench's isolated ./browser/data/cookies.json — NEVER user's browser cookies!
		for _, c := range cookiesForUpstreamURL(projectRoot, targetURL) {
			upReq.AddCookie(c)
		}

		resp, err := client.Do(upReq)
		if err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprintf(w, `<!doctype html><html><body style="font-family:monospace;padding:16px"><h3>WBBrowser Host Network Error</h3><p>%s</p><p>URL: %s</p></body></html>`,
				htmlEscape(err.Error()), htmlEscape(targetURL.String()))
			return
		}
		defer resp.Body.Close()

		// Save upstream Set-Cookie strictly into isolated ./browser/data/cookies.json — NEVER send to user's browser!
		storeUpstreamCookies(projectRoot, targetURL, resp.Cookies())

		// Handle redirects through the proxy
		if loc := resp.Header.Get("Location"); loc != "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			next := proxyLinkFor(proxyPrefix, targetURL, loc)
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			http.Redirect(w, r, next, resp.StatusCode)
			return
		}

		// Set isolated framing headers (never leak Set-Cookie, strip X-Frame-Options/CSP, block hardware & direct network egress)
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), usb=(), bluetooth=(), clipboard-read=(), clipboard-write=(), display-capture=()")
		w.Header().Set("Content-Security-Policy", "default-src 'self' data: blob: 'unsafe-inline' 'unsafe-eval'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'self'")

		ct := resp.Header.Get("Content-Type")
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}

		lowerCT := strings.ToLower(ct)
		if strings.Contains(lowerCT, "text/html") {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
			rewritten := rewriteHTMLDocument(raw, proxyPrefix, targetURL, cfg)
			if r.Method == http.MethodGet {
				st := loadBrowserState(projectRoot)
				st.LastURL = targetURL.String()
				saveBrowserState(projectRoot, st)
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(rewritten)
			return
		}
		if strings.Contains(lowerCT, "text/css") {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write([]byte(rewriteCSS(string(raw), proxyPrefix, targetURL)))
			return
		}

		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 24*1024*1024))
	})

	// Isolated Browser Settings (./browser/config/settings.json)
	mux.HandleFunc("/api/browser/settings", func(w http.ResponseWriter, r *http.Request) {
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"settings": loadBrowserSettings(projectRoot),
				"cookies":  countStoredCookies(projectRoot),
			})
		case http.MethodPost:
			var cfg browserSettings
			if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&cfg); err != nil {
				http.Error(w, "invalid settings JSON", http.StatusBadRequest)
				return
			}
			if err := saveBrowserSettings(projectRoot, cfg); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(loadBrowserSettings(projectRoot))
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// Clear isolated cookies, session history, and cache
	mux.HandleFunc("/api/browser/action", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Query().Get("op") {
		case "clear-data":
			if err := clearBrowserDataAndCache(projectRoot); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("Cleared isolated cookies, history, and cache in ./browser/"))
		default:
			http.Error(w, "unknown browser op", http.StatusBadRequest)
		}
	})
}

var errUnusedBrowserImport = errors.New("")
