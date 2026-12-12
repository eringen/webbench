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
	"golang.org/x/net/publicsuffix"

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

type proxyTrafficEntry struct {
	ID          uint64 `json:"id"`
	Time        string `json:"time"`
	Method      string `json:"method"`
	URL         string `json:"url"`
	Status      int    `json:"status"`
	ContentType string `json:"contentType,omitempty"`
	Bytes       int64  `json:"bytes"`
	DurationMS  int64  `json:"durationMs"`
	CookiesSent int    `json:"cookiesSent"`
	CookiesSet  int    `json:"cookiesSet"`
	Error       string `json:"error,omitempty"`
}

const maxProxyTrafficEntries = 300

var (
	browserDataMu      sync.Mutex
	proxyTokensMu      sync.RWMutex
	proxyTokens        = map[string]proxyTokenEntry{} // proxyTok -> owner session
	ownerProxyTok      = map[string]string{}          // ownerToken -> proxyTok
	proxyTrafficMu     sync.Mutex
	proxyTrafficSeq    uint64
	proxyTrafficLog    = map[string][]proxyTrafficEntry{} // ownerToken -> recent entries
	webbenchListenPort int

	proxyRequests     = make(chan struct{}, 16)
	proxyTransportsMu sync.Mutex
	proxyTransports   = map[[2]bool]*http.Transport{}

	cssURLRe = regexp.MustCompile(`(?i)url\(\s*(['"]?)([^)'"]+)['"]?\s*\)`)
)

// Four policy combinations share bounded connection pools. Environment proxies
// are deliberately disabled: they would bypass destination IP validation.
func browserProxyTransport(cfg browserSettings) *http.Transport {
	key := [2]bool{cfg.AllowLocalNetwork, cfg.InsecureTLS}
	proxyTransportsMu.Lock()
	defer proxyTransportsMu.Unlock()
	if tr := proxyTransports[key]; tr != nil {
		return tr
	}
	tr := &http.Transport{
		DialContext:     isolatedProxyDialContext(cfg.AllowLocalNetwork),
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: cfg.InsecureTLS}, // explicitly opted-in LAN certificates
		MaxIdleConns:    32, MaxIdleConnsPerHost: 4, MaxConnsPerHost: 8,
		IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second, MaxResponseHeaderBytes: 64 * 1024,
	}
	proxyTransports[key] = tr
	return tr
}

func applyProxySecurityHeaders(w http.ResponseWriter, allowJS bool) {
	h := w.Header()
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), usb=(), bluetooth=(), clipboard-read=(), clipboard-write=(), display-capture=()")
	sandbox := "sandbox allow-forms"
	if allowJS {
		sandbox += " allow-scripts"
	}
	// A response header also protects direct/top-level navigation to the proxy.
	// Never grant allow-same-origin: upstream pages must remain an opaque origin.
	h.Set("Content-Security-Policy", "default-src 'self' data: blob: 'unsafe-inline' 'unsafe-eval'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'; "+sandbox)
}

func readUpstreamDocument(body io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("upstream document too large")
	}
	return data, nil
}

func recordProxyTraffic(ownerToken string, e proxyTrafficEntry) {
	if ownerToken == "" {
		return
	}
	proxyTrafficMu.Lock()
	defer proxyTrafficMu.Unlock()
	proxyTrafficSeq++
	e.ID = proxyTrafficSeq
	if e.Time == "" {
		e.Time = time.Now().Format("15:04:05.000")
	}
	if semi := strings.Index(e.ContentType, ";"); semi >= 0 {
		e.ContentType = strings.TrimSpace(e.ContentType[:semi])
	}
	list := append(proxyTrafficLog[ownerToken], e)
	if len(list) > maxProxyTrafficEntries {
		list = list[len(list)-maxProxyTrafficEntries:]
	}
	proxyTrafficLog[ownerToken] = list
}

func getProxyTraffic(ownerToken string) []proxyTrafficEntry {
	proxyTrafficMu.Lock()
	defer proxyTrafficMu.Unlock()
	src := proxyTrafficLog[ownerToken]
	out := make([]proxyTrafficEntry, len(src))
	copy(out, src)
	return out
}

func clearProxyTraffic(ownerToken string) {
	if ownerToken == "" {
		return
	}
	proxyTrafficMu.Lock()
	delete(proxyTrafficLog, ownerToken)
	proxyTrafficMu.Unlock()
}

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
	// These metadata endpoints are not link-local (Alibaba ECS and EC2 IPv6).
	if ip.Equal(net.ParseIP("100.100.100.200")) || ip.Equal(net.ParseIP("fd00:ec2::254")) {
		return true, "cloud metadata IP blocked"
	}
	// Always block Webbench's own loopback listener port even when LAN browsing is enabled
	if ip.IsLoopback() && webbenchListenPort > 0 && port == webbenchListenPort {
		return true, "access to Webbench server itself is blocked"
	}
	if !allowLocalNet {
		if ip.IsLoopback() {
			return true, "loopback access blocked (enable 'Allow Local/LAN Network' in WBBrowser Settings if needed)"
		}
		v4 := ip.To4()
		sharedAddress := v4 != nil && v4[0] == 100 && v4[1]&0xc0 == 64
		if ip.IsPrivate() || sharedAddress {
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
	data, err := readRegularFile(p.CookiesFile, 16*1024*1024)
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
		if !c.HostOnly {
			suffix, _ := publicsuffix.PublicSuffix(c.Domain)
			if suffix == c.Domain {
				continue
			}
		}
		if len(c.Name)+len(c.Value) > 4096 || len(live) >= 3000 {
			continue
		}
		if !c.Expires.IsZero() && c.Expires.Before(now) {
			continue
		}
		live = append(live, c)
	}
	return live
}

func loadStoredCookies(root string) []storedCookie {
	browserDataMu.Lock()
	defer browserDataMu.Unlock()
	list := loadStoredCookiesLocked(root)
	if list == nil {
		return []storedCookie{}
	}
	return list
}

func saveStoredCookiesLocked(root string, cookies []storedCookie) {
	p, err := ensureBrowserStorage(root)
	if err != nil {
		return
	}
	b, _ := json.MarshalIndent(cookies, "", "  ")
	_ = writeMetadataFile(p.CookiesFile, append(b, '\n'), 0600)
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
	return reqPath == cPath || (strings.HasPrefix(reqPath, cPath) && (strings.HasSuffix(cPath, "/") || strings.HasPrefix(strings.TrimPrefix(reqPath, cPath), "/")))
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
		if !hostOnly {
			suffix, _ := publicsuffix.PublicSuffix(dom)
			if dom == suffix {
				continue
			}
		}
		if len(ic.Name)+len(ic.Value) > 4096 {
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
		// Evict the oldest entry rather than allowing remote sites unbounded storage.
		if len(all) >= 3000 {
			all = all[len(all)-2999:]
		}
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
	clearProxyTraffic(ownerToken)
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
function sendDT(kind,data){try{var m=Object.assign({type:'wb-proxy-dt',kind:kind,ts:Date.now()},data||{});window.parent.postMessage(m,'*');}catch(e){}}
function fmtVal(v){if(v===null)return 'null';if(v===undefined)return 'undefined';if(typeof v==='string')return v;if(v instanceof Error)return v.stack||v.message||String(v);try{return JSON.stringify(v);}catch(e){return String(v);}}
var mem=function(){var d=Object.create(null);return{getItem:function(k){return k in d?d[k]:null;},setItem:function(k,v){d[String(k)]=String(v);},removeItem:function(k){delete d[k];},clear:function(){d=Object.create(null);},key:function(i){return Object.keys(d)[i]||null;},get length(){return Object.keys(d).length;},_dump:function(){return Object.assign({},d);}};};
var ls=mem(),ss=mem();
try{Object.defineProperty(window,'localStorage',{value:ls,configurable:true});}catch(e){}
try{Object.defineProperty(window,'sessionStorage',{value:ss,configurable:true});}catch(e){}
['log','info','warn','error'].forEach(function(lv){var orig=console[lv];console[lv]=function(){try{var parts=[];for(var i=0;i<arguments.length;i++)parts.push(fmtVal(arguments[i]));sendDT('console',{level:lv,text:parts.join(' ')});}catch(e){}if(orig)return orig.apply(console,arguments);};});
window.addEventListener('error',function(e){sendDT('console',{level:'error',text:(e.message||'Script error')+(e.lineno?' (line '+e.lineno+')':'')});});
window.addEventListener('unhandledrejection',function(e){sendDT('console',{level:'error',text:'Unhandled rejection: '+fmtVal(e.reason)});});
if(window.fetch){var origFetch=window.fetch;window.fetch=function(input,init){var t0=Date.now(),m=(init&&init.method)||'GET',rawU=typeof input==='string'?input:(input&&input.url)||'';try{if(typeof input==='string')input=rw(input);else if(input&&input.url)input=new Request(rw(input.url),input);}catch(e){}return origFetch.call(this,input,init).then(function(r){sendDT('net',{method:m.toUpperCase(),url:rawU,status:r.status,ms:Date.now()-t0});return r;},function(err){sendDT('net',{method:m.toUpperCase(),url:rawU,status:'ERR',ms:Date.now()-t0});throw err;});};}
if(window.XMLHttpRequest){var origOpen=XMLHttpRequest.prototype.open,origSend=XMLHttpRequest.prototype.send;XMLHttpRequest.prototype.open=function(m,u){this._wbM=String(m||'GET').toUpperCase();this._wbU=String(u||'');var a=[].slice.call(arguments);a[1]=rw(u);return origOpen.apply(this,a);};XMLHttpRequest.prototype.send=function(){var x=this,t0=Date.now();x.addEventListener('loadend',function(){sendDT('net',{method:x._wbM||'GET',url:x._wbU||'',status:x.status||0,ms:Date.now()-t0});});return origSend.apply(this,arguments);};}
window.addEventListener('message',function(ev){var d=ev.data;if(!d||d.type!=='wb-dt-cmd')return;if(d.cmd==='eval'){try{var res=(0,eval)(String(d.code||''));sendDT('eval-result',{ok:true,text:fmtVal(res)});}catch(err){sendDT('eval-result',{ok:false,text:fmtVal(err)});}}else if(d.cmd==='dom'){var h='';try{h=(document.documentElement&&document.documentElement.outerHTML)||'';}catch(e){}if(h.length>65536)h=h.slice(0,65536)+'\n<!-- truncated at 64 KB -->';sendDT('dom',{html:h,title:document.title||'',url:B,links:document.links?document.links.length:0,scripts:document.scripts?document.scripts.length:0,images:document.images?document.images.length:0});}else if(d.cmd==='storage'){sendDT('storage',{local:ls._dump(),session:ss._dump()});}});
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
					`<button type="button" class="wb-btn" data-br-act="devtools" title="Toggle WBBrowser Developer Tools">DevTools</button>`+
					`<button type="button" class="wb-btn" data-br-act="traffic" title="Watch live WBBrowser server-side proxy traffic">Proxy Log</button>`+
					`<button type="button" class="wb-btn" data-br-act="settings">Settings</button>`+
					`<button type="button" class="wb-btn" data-br-act="clear-data">Clear Data</button>`+
					`</div>`,
				htmlEscape(initialURL),
			))
			stage := wbui.Raw(fmt.Sprintf(
				`<div class="wb-browser-stage" data-br-stage>`+
					`<iframe class="wb-proxy-frame" data-br-frame sandbox="%s" referrerpolicy="no-referrer" src="%s" title="WBBrowser Isolated Host Viewport"></iframe>`+
					`</div>`+
					`<div class="wb-browser-devtools" data-br-devtools hidden></div>`+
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
		applyProxySecurityHeaders(w, false)
		proxyTok := strings.TrimPrefix(r.URL.Path, "/api/proxy/")
		if proxyTok == "" || strings.Contains(proxyTok, "/") {
			http.Error(w, "invalid proxy token", http.StatusForbidden)
			return
		}
		tokEntry, ok := lookupProxyToken(proxyTok)
		if !ok {
			http.Error(w, "proxy session expired or unauthorized", http.StatusUnauthorized)
			return
		}
		select {
		case proxyRequests <- struct{}{}:
			defer func() { <-proxyRequests }()
		default:
			http.Error(w, "proxy busy", http.StatusTooManyRequests)
			return
		}
		owner := lookupSession(tokEntry.OwnerToken, false)
		if owner == nil {
			http.Error(w, "proxy session expired", http.StatusUnauthorized)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stopCancel := context.AfterFunc(owner.ctx, cancel)
		defer stopCancel()
		startTime := time.Now()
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
		applyProxySecurityHeaders(w, cfg.AllowJS)
		proxyPrefix := "/api/proxy/" + proxyTok

		client := &http.Client{
			Transport: browserProxyTransport(cfg),
			Timeout:   25 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}

		var bodyReader io.Reader
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			body, ok := readRequestBody(w, r, 8*1024*1024)
			if !ok {
				return
			}
			bodyReader = bytes.NewReader(body)
		}
		upReq, err := http.NewRequestWithContext(ctx, r.Method, targetURL.String(), bodyReader)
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
		sentCookies := cookiesForUpstreamURL(projectRoot, targetURL)
		for _, c := range sentCookies {
			upReq.AddCookie(c)
		}

		resp, err := client.Do(upReq)
		if err != nil {
			recordProxyTraffic(tokEntry.OwnerToken, proxyTrafficEntry{
				Method:      r.Method,
				URL:         targetURL.String(),
				Status:      http.StatusBadGateway,
				DurationMS:  time.Since(startTime).Milliseconds(),
				CookiesSent: len(sentCookies),
				Error:       err.Error(),
			})
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprintf(w, `<!doctype html><html><body style="font-family:monospace;padding:16px"><h3>WBBrowser Host Network Error</h3><p>%s</p><p>URL: %s</p></body></html>`,
				htmlEscape(err.Error()), htmlEscape(targetURL.String()))
			return
		}
		defer resp.Body.Close()

		// Save upstream Set-Cookie strictly into isolated ./browser/data/cookies.json — NEVER send to user's browser!
		upCookies := resp.Cookies()
		storeUpstreamCookies(projectRoot, targetURL, upCookies)

		// Handle redirects through the proxy
		if loc := resp.Header.Get("Location"); loc != "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			nextURL, err := targetURL.Parse(loc)
			if err != nil || (nextURL.Scheme != "http" && nextURL.Scheme != "https") || nextURL.User != nil {
				http.Error(w, "invalid upstream redirect", http.StatusBadGateway)
				return
			}
			next := proxyPrefix + "?u=" + url.QueryEscape(nextURL.String())
			recordProxyTraffic(tokEntry.OwnerToken, proxyTrafficEntry{
				Method:      r.Method,
				URL:         targetURL.String(),
				Status:      resp.StatusCode,
				ContentType: "redirect -> " + loc,
				DurationMS:  time.Since(startTime).Milliseconds(),
				CookiesSent: len(sentCookies),
				CookiesSet:  len(upCookies),
			})
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			http.Redirect(w, r, next, resp.StatusCode)
			return
		}

		ct := resp.Header.Get("Content-Type")
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}

		lowerCT := strings.ToLower(ct)
		if strings.Contains(lowerCT, "text/html") {
			raw, err := readUpstreamDocument(resp.Body, 8*1024*1024)
			if err != nil {
				http.Error(w, "incomplete or oversized upstream HTML", http.StatusBadGateway)
				return
			}
			rewritten := rewriteHTMLDocument(raw, proxyPrefix, targetURL, cfg)
			if r.Method == http.MethodGet {
				st := loadBrowserState(projectRoot)
				st.LastURL = targetURL.String()
				saveBrowserState(projectRoot, st)
			}
			recordProxyTraffic(tokEntry.OwnerToken, proxyTrafficEntry{
				Method:      r.Method,
				URL:         targetURL.String(),
				Status:      resp.StatusCode,
				ContentType: ct,
				Bytes:       int64(len(rewritten)),
				DurationMS:  time.Since(startTime).Milliseconds(),
				CookiesSent: len(sentCookies),
				CookiesSet:  len(upCookies),
			})
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(rewritten)
			return
		}
		if strings.Contains(lowerCT, "text/css") {
			raw, err := readUpstreamDocument(resp.Body, 4*1024*1024)
			if err != nil {
				http.Error(w, "incomplete or oversized upstream CSS", http.StatusBadGateway)
				return
			}
			rewritten := []byte(rewriteCSS(string(raw), proxyPrefix, targetURL))
			recordProxyTraffic(tokEntry.OwnerToken, proxyTrafficEntry{
				Method:      r.Method,
				URL:         targetURL.String(),
				Status:      resp.StatusCode,
				ContentType: ct,
				Bytes:       int64(len(rewritten)),
				DurationMS:  time.Since(startTime).Milliseconds(),
				CookiesSent: len(sentCookies),
				CookiesSet:  len(upCookies),
			})
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(rewritten)
			return
		}

		const maxStreamBytes = 24 * 1024 * 1024
		if resp.ContentLength > maxStreamBytes {
			http.Error(w, "upstream response too large", http.StatusBadGateway)
			return
		}
		if resp.ContentLength >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
		}
		w.WriteHeader(resp.StatusCode)
		if r.Method == http.MethodHead {
			return
		}
		n, copyErr := io.Copy(w, io.LimitReader(resp.Body, maxStreamBytes))
		if copyErr == nil {
			// Detect an unknown-length stream crossing the cap; never send a
			// successful chunk terminator for a truncated or broken response.
			if _, err := io.CopyN(io.Discard, resp.Body, 1); err != io.EOF {
				copyErr = errors.New("incomplete or oversized upstream response")
			}
		}
		errorText := ""
		if copyErr != nil {
			errorText = copyErr.Error()
		}
		recordProxyTraffic(tokEntry.OwnerToken, proxyTrafficEntry{
			Method:      r.Method,
			URL:         targetURL.String(),
			Status:      resp.StatusCode,
			ContentType: ct,
			Bytes:       n,
			Error:       errorText,
			DurationMS:  time.Since(startTime).Milliseconds(),
			CookiesSent: len(sentCookies),
			CookiesSet:  len(upCookies),
		})
		if copyErr != nil {
			panic(http.ErrAbortHandler)
		}
	})

	// Live Server-Side Proxy Traffic Log for debugging/watching WBBrowser traffic
	mux.HandleFunc("/api/browser/traffic", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil || auth.UID != strconv.Itoa(os.Geteuid()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"entries": getProxyTraffic(auth.Token),
		})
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
			cookies := loadStoredCookies(projectRoot)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"settings":   loadBrowserSettings(projectRoot),
				"cookies":    len(cookies),
				"cookieList": cookies,
			})
		case http.MethodPost:
			var cfg browserSettings
			if !decodeRequestJSON(w, r, 32*1024, &cfg) {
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
		case "clear-traffic":
			clearProxyTraffic(auth.Token)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("Cleared proxy traffic log"))
		default:
			http.Error(w, "unknown browser op", http.StatusBadRequest)
		}
	})
}

var errUnusedBrowserImport = errors.New("")
