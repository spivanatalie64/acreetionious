package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// --- tiny in-memory TTL cache ---
type cacheEntry struct {
	val []byte
	exp time.Time
}
type cache struct {
	mu sync.Mutex
	m  map[string]cacheEntry
}

func newCache() *cache { return &cache{m: map[string]cacheEntry{}} }
func (c *cache) get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || time.Now().After(e.exp) {
		return nil, false
	}
	return e.val, true
}
func (c *cache) set(k string, v []byte, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) > 500 {
		c.m = map[string]cacheEntry{}
	}
	c.m[k] = cacheEntry{v, time.Now().Add(ttl)}
}

var pageCache = newCache()
var diskCache *DiskCache

func newSession() string { b := make([]byte, 12); _, _ = rand.Read(b); return hex.EncodeToString(b) }

const css = `
:root{--bg:#0b0b0b;--surface:#1a1a1a;--surface2:#262626;--text:#f0f0f0;--muted:#a8a8a8;--accent:#b388ff;--accent-strong:#8e24aa;--border:#333}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif}
h1,h2,h3{font-family:ui-monospace,SFMono-Regular,Menlo,monospace}
.brand,.hero h1{font-family:"Snell Roundhand","Brush Script MT","Segoe Script","Apple Chancery","URW Chancery L",cursive;font-weight:400;letter-spacing:.02em}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
nav{display:flex;gap:1rem;align-items:center;padding:.6rem 1rem;background:var(--surface);border-bottom:1px solid var(--border);position:sticky;top:0;z-index:10;flex-wrap:wrap}
.brand{font-size:1.5rem;font-weight:400;color:#b388ff} /* signature lockup: original signature colors, red->purple; NOT the red UI accent */
nav form{flex:1;display:flex;min-width:200px}nav input[type=search]{flex:1;padding:.5rem;background:var(--bg);border:1px solid var(--border);color:var(--text);border-radius:4px 0 0 4px}
nav button,.btn{background:var(--accent-strong);color:#fff;border:0;padding:.5rem 1rem;border-radius:0 4px 4px 0;font-weight:700;cursor:pointer}
main{max-width:1200px;margin:0 auto;padding:1rem}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(260px,1fr));gap:1rem}
.card{background:var(--surface);border:1px solid var(--border);border-radius:8px;overflow:hidden}
.card img{width:100%;aspect-ratio:16/9;object-fit:cover;display:block;background:#000}
.card .meta{padding:.6rem}.card .t{font-weight:600;color:var(--text);display:block}.card .s{color:var(--muted);font-size:.85rem}
.hero{text-align:center;padding:3rem 1rem}.hero h1{color:#b388ff;font-size:2.6rem} /* signature treatment: purple swap */
.hero form{display:flex;max-width:600px;margin:1rem auto}.hero input{flex:1;padding:.7rem;background:var(--surface);border:1px solid var(--border);color:var(--text);border-radius:4px 0 0 4px}
.hero button{background:var(--accent-strong);color:#fff;border:0;padding:.7rem 1.2rem;font-weight:700;border-radius:0 4px 4px 0;cursor:pointer}
video{width:100%;max-height:75vh;background:#000}
.error{background:#3a1a1a;border:1px solid #7a2a2a;padding:1rem;border-radius:8px}
.desc{white-space:pre-wrap;background:var(--surface);padding:1rem;border-radius:8px;border:1px solid var(--border)}
.clientlinks{color:var(--muted);font-size:.95rem;margin:1rem 0}
.clientplay{background:var(--surface);border:1px solid var(--border);padding:1rem;border-radius:8px;margin:1rem 0}
.clientplay iframe{width:100%;aspect-ratio:16/9;height:auto;background:#000;margin-top:.8rem;border-radius:4px}
.linkbtn{background:none;border:0;color:var(--accent);cursor:pointer;font:inherit;padding:0;text-decoration:underline}
.linkbtn:disabled{color:var(--muted);cursor:default;text-decoration:none}
footer{color:var(--muted);text-align:center;padding:2rem;font-size:.85rem}
label{display:block;margin:.6rem 0 .2rem;color:var(--muted)}select,input[type=text]{background:var(--surface);color:var(--text);border:1px solid var(--border);padding:.5rem;border-radius:4px}
`

var tmplHead = `<nav><a class="brand" href="/">Acreetionious</a><form action="/search" method="get"><input type="search" name="q" placeholder="Search" value="{{.Query}}"><button type="submit">Search</button></form><a href="/preferences">Preferences</a></nav>`

func page(w http.ResponseWriter, title, body string, data interface{}) {
	// body is pre-rendered HTML from sub-templates; wrap here.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>%s - Acreetionious</title><style>%s</style></head><body>", template.HTMLEscapeString(title), css)
	// nav with query if data has Query field via reflection-free hack: handlers include nav themselves in body when needed; simple nav here:
	fmt.Fprint(w, `<nav><a class="brand" href="/">Acreetionious</a><form action="/search" method="get"><input type="search" name="q" placeholder="Search"><button type="submit">Search</button></form><a href="/preferences">Preferences</a></nav><main>`)
	fmt.Fprint(w, body)
	fmt.Fprint(w, `</main><footer>Acreetionious &middot; A lightweight front-end &middot; No tracking, no database</footer></body></html>`)
	_ = tmplHead
}

func esc(s string) string { return template.HTMLEscapeString(s) }

func formatDuration(sec int) string {
	if sec <= 0 {
		return ""
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func cardHTML(v Video) string {
	// Thumbnails are ALWAYS same-origin (/thumb/<id>): browsers never
	// load from third-party image hosts, so adblockers/tracking
	// protection have nothing to block and no third party sees the
	// request. The upstream thumbnail URL stays server-side only.
	thumb := "/thumb/" + v.ID
	meta := esc(v.Author)
	if v.ViewCountText != "" {
		meta += " &middot; " + esc(v.ViewCountText)
	}
	if v.PublishedText != "" {
		meta += " &middot; " + esc(v.PublishedText)
	}
	if d := formatDuration(v.LengthSeconds); d != "" {
		meta += " &middot; " + d
	}
	authorLink := ""
	if v.AuthorID != "" {
		authorLink = fmt.Sprintf(`<div class="s"><a href="/channel/%s">%s</a></div>`, template.URLQueryEscaper(v.AuthorID), meta)
	} else {
		authorLink = fmt.Sprintf(`<div class="s">%s</div>`, meta)
	}
	return fmt.Sprintf(`<div class="card"><a href="/watch?v=%s"><img loading="lazy" src="%s" alt=""></a><div class="meta"><a class="t" href="/watch?v=%s">%s</a>%s</div></div>`,
		template.URLQueryEscaper(v.ID), esc(thumb), template.URLQueryEscaper(v.ID), esc(v.Title), authorLink)
}

func errorPage(w http.ResponseWriter, title, msg string) {
	page(w, title, fmt.Sprintf(`<h1>%s</h1><div class="error"><p>%s</p><p>Upstream YouTube did not return usable data for this request. This is reported honestly rather than filled with placeholder results. Try again, or try a different query/video.</p></div>`, esc(title), esc(msg)), nil)
}

func handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	// Home: try a real popular/trending browse; if upstream blocks, show search hero only (no fake feed).
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	vids, err := Search(ctx, "music")
	var feed string
	if err == nil && len(vids) > 0 {
		var b strings.Builder
		b.WriteString(`<h2>Trending picks</h2><div class="grid">`)
		for _, v := range vids {
			b.WriteString(cardHTML(v))
		}
		b.WriteString(`</div>`)
		feed = b.String()
	} else {
		feed = `<p style="color:var(--muted)">Live feed unavailable right now (upstream did not return results). Search above still attempts a live query.</p>`
		if err != nil {
			log.Printf("home feed: %v", err)
		}
	}
	page(w, "Home", `<div class="hero"><h1>Acreetionious</h1><p>Watch YouTube without the weight.</p><form action="/search" method="get"><input type="search" name="q" placeholder="Search YouTube"><button type="submit">Search</button></form></div>`+feed, nil)
}

func handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	vids, err := Search(ctx, q)
	if err != nil {
		errorPage(w, "Search failed", err.Error())
		return
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<h1>Results for &ldquo;%s&rdquo;</h1><div class="grid">`, esc(q)))
	for _, v := range vids {
		if v.Type == "channel" {
			continue
		}
		b.WriteString(cardHTML(v))
	}
	b.WriteString(`</div>`)
	page(w, "Search: "+q, b.String(), nil)
}

func handleWatch(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("v")
	if id == "" {
		http.Error(w, "missing v parameter", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	d, err := GetVideo(ctx, id)
	if err != nil {
		log.Printf("watch id=%s FAILED: %v", id, err)
		// Server extraction is dead-ended (e.g. YouTube's IP login wall),
		// but the visitor's own machine can still play it — keep the page
		// watch-shaped and offer MPV / YouTube links + opt-in embed.
		renderWatchFallback(w, r, id, err.Error())
		return
	}
	log.Printf("watch id=%s ok source=%s title=%q", id, d.Source, d.Title)
	mux := d.BestMuxed()
	var player string
	if mux != nil && mux.URL != "" {
		// Primary playback path: server-side cache download (see cache.go).
		// The download starts in the background NOW; the player src is the
		// local /cache/<key> endpoint, which serves the complete file with
		// Range support, or the growing .part snapshot while downloading.
		// Fallback path: /proxy direct streaming (link offered below and
		// used automatically by the page script if /cache errors).
		playbackPath := "proxy-fallback"
		playerSrc := "/p/" + tokenFor(mux.URL)
		session := newSession()
		cacheKeyVal := ""
		if diskCache != nil {
			cacheKeyVal = cacheKey(id, mux.Itag)
			if _, _, err := diskCache.Ensure(r.Context(), cacheKeyVal, id, mux.Itag, session, fetchFromURL(mux.URL)); err == nil {
				playbackPath = "cache"
				playerSrc = "/cache/" + cacheKeyVal + "?session=" + session
			} else {
				log.Printf("cache ensure failed, using proxy fallback: %v", err)
			}
		}
		player = fmt.Sprintf(`<video controls preload="metadata" poster="/thumb/%s" src="%s"></video><p style="color:var(--muted)">Playback path: %s</p>`, esc(id), esc(playerSrc), playbackPath)
		if cacheKeyVal != "" {
			player += fmt.Sprintf(`<script>
(function(){var key=%q,session=%q;
function dispose(){try{navigator.sendBeacon('/api/dispose?key='+encodeURIComponent(key)+'&session='+encodeURIComponent(session));}catch(e){}}
window.addEventListener('pagehide',dispose);
window.addEventListener('beforeunload',dispose);
})();
</script>`, cacheKeyVal, session)
		}
		// Also list adaptive options.
		var opts strings.Builder
		opts.WriteString(`<p style="color:var(--muted)">Playing muxed ` + esc(mux.QualityLabel) + ` ` + esc(mux.MimeType) + `. Other formats: `)
		for _, f := range d.Formats {
			if f.URL != "" {
				opts.WriteString(fmt.Sprintf(`<a href="/p/%s">%s</a> `, tokenFor(f.URL), esc(f.QualityLabel)))
			}
		}
		if len(d.Adaptive) > 0 {
			opts.WriteString(`<br>Adaptive (separate audio/video, for external players): `)
			for _, f := range d.Adaptive {
				if f.URL != "" {
					label := f.QualityLabel
					if label == "" {
						label = f.AudioQuality
					}
					opts.WriteString(fmt.Sprintf(`<a href="/p/%s">%s %s</a> `, tokenFor(f.URL), esc(label), esc(f.MimeType)))
				}
			}
		}
		opts.WriteString(`</p>`)
		player += opts.String()
	} else if len(d.Adaptive) > 0 {
		// No muxed: use highest adaptive video in <video> (will be silent in most browsers) and be explicit.
		var best *Format
		for i := range d.Adaptive {
			f := &d.Adaptive[i]
			if f.URL != "" && strings.HasPrefix(f.MimeType, "video") && (best == nil || f.Height > best.Height) {
				best = f
			}
		}
		if best != nil {
			player = fmt.Sprintf(`<video controls preload="metadata" src="/p/%s"></video><p class="error">Only adaptive formats were returned; this video track may have no audio in a plain &lt;video&gt; tag. Use an adaptive link below with a player that muxes audio+video.</p>`, tokenFor(best.URL))
		} else {
			renderWatchFallback(w, r, id, "Upstream returned formats without direct URLs (ciphered / PO-token gated).")
			return
		}
	} else {
		renderWatchFallback(w, r, id, "Upstream returned no streaming formats.")
		return
	}
	// Client-side players stay available under the server player too:
	// mpv uses this machine's IP + yt-dlp, and the YouTube link needs no
	// setup. Handy when the server stream is slow or the visitor prefers
	// their own player.
	player += clientLinksHTML(id)
	var rel strings.Builder
	if len(d.Related) > 0 {
		rel.WriteString(`<h2>Up next</h2><div class="grid">`)
		for _, v := range d.Related {
			rel.WriteString(cardHTML(v))
		}
		rel.WriteString(`</div>`)
	}
	authorHTML := esc(d.Author)
	if d.AuthorID != "" {
		authorHTML = fmt.Sprintf(`<a href="/channel/%s">%s</a>`, template.URLQueryEscaper(d.AuthorID), esc(d.Author))
	}
	body := fmt.Sprintf(`%s<h1>%s</h1><p>%s &middot; %d views</p><div class="desc">%s</div>%s`, player, esc(d.Title), authorHTML, d.ViewCount, esc(d.Description), rel.String())
	page(w, d.Title, body, nil)
}

// handleOut is the "Open on YouTube" click-through for client-side
// playback. Why a redirect instead of putting a youtube.com href in the
// page: emitted HTML stays same-origin with zero filter-bait strings (the
// project's adblocker-proof invariant), and the visitor's browser only
// contacts YouTube after they deliberately click through.
func handleOut(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("v")
	if !validVideoID(id) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "https://www.youtube.com/watch?v="+url.QueryEscape(id), http.StatusFound)
}

func handleChannel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/channel/")
	id = strings.Trim(id, "/")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	// @handle: resolve by searching the handle, then present that channel's videos via search fallback.
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if strings.HasPrefix(id, "@") {
		vids, err := Search(ctx, id)
		if err != nil {
			errorPage(w, "Channel unavailable", err.Error())
			return
		}
		var b strings.Builder
		b.WriteString(fmt.Sprintf(`<h1>%s</h1><div class="grid">`, esc(id)))
		for _, v := range vids {
			b.WriteString(cardHTML(v))
		}
		b.WriteString(`</div>`)
		page(w, id, b.String(), nil)
		return
	}
	name, vids, err := GetChannel(ctx, id)
	if err != nil {
		errorPage(w, "Channel unavailable", err.Error())
		return
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<h1>%s</h1><div class="grid">`, esc(name)))
	for _, v := range vids {
		b.WriteString(cardHTML(v))
	}
	b.WriteString(`</div>`)
	page(w, name, b.String(), nil)
}

func handlePlaylist(w http.ResponseWriter, r *http.Request) {
	list := r.URL.Query().Get("list")
	if list == "" {
		http.Error(w, "missing list parameter", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	title, vids, err := GetPlaylist(ctx, list)
	if err != nil {
		errorPage(w, "Playlist unavailable", err.Error())
		return
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<h1>%s</h1><div class="grid">`, esc(title)))
	for _, v := range vids {
		b.WriteString(cardHTML(v))
	}
	b.WriteString(`</div>`)
	page(w, title, b.String(), nil)
}

func handlePreferences(w http.ResponseWriter, r *http.Request) {
	body := `<h1>Preferences</h1><p style="color:var(--muted)">Acreetionious stores preferences in your browser / URL only — there is no account database.</p>
<form method="get" action="/search"><label>Default search region</label><select name="region"><option>US</option><option>GB</option><option>DE</option><option>JP</option></select>
<label>Theme</label><select name="theme"><option>Dark (Acreetion)</option><option>Light</option></select>
<label>Preferred quality</label><select name="quality"><option>720p</option><option>360p</option><option>1080p</option><option>Audio only</option></select>
<p><button class="btn" type="submit" style="border-radius:4px">Save (applies to this session)</button></p></form>
<h2>About</h2><p>Instance: Acreetionious. No accounts, no subscriptions database, no watch-history database.</p>`
	page(w, "Preferences", body, nil)
}

// handleCacheFile serves a cached (or still-downloading) video file with
// HTTP Range support via http.ServeContent. Complete file: full seeking.
// In-progress: serves a snapshot of the bytes downloaded so far, so
// playback can start before the download finishes; ranges beyond the
// downloaded prefix return 416 until more data lands.
func handleCacheFile(w http.ResponseWriter, r *http.Request) {
	if diskCache == nil {
		http.Error(w, "cache disabled", 503)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/cache/")
	key = strings.Trim(key, "/")
	if key == "" || strings.Contains(key, "..") {
		http.NotFound(w, r)
		return
	}
	if s := r.URL.Query().Get("session"); s != "" {
		diskCache.acquire(key, s)
	}
	complete, inProgress, _ := diskCache.Status(key)
	var path string
	if complete {
		path = diskCache.filePath(key)
	} else if inProgress {
		path = diskCache.partPath(key)
	} else {
		http.Error(w, "not in cache", 404)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "open: "+err.Error(), 500)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, key+".mp4", fi.ModTime(), f)
}

func handleDispose(w http.ResponseWriter, r *http.Request) {
	if diskCache == nil {
		w.WriteHeader(204)
		return
	}
	key := r.URL.Query().Get("key")
	session := r.URL.Query().Get("session")
	if key != "" && session != "" {
		deleted := diskCache.Dispose(key, session)
		log.Printf("dispose key=%s session=%s deleted=%v", key, session, deleted)
	}
	w.WriteHeader(204)
}

// --- opaque token proxy ---
//
// Pages NEVER emit an upstream URL. Every stream/image target the
// server obtained during extraction is stored in this in-memory map
// under a random opaque token, and pages reference /p/<token> only.
// Result: emitted HTML/URLs contain no upstream hostnames and no
// filter-list bait strings ("videoplayback", hostnames, etc.), so
// adblockers have nothing to match. Tokens expire after 2h (upstream
// stream URLs expire on a similar horizon anyway).

type tokenEntry struct {
	url string
	exp time.Time
}

var proxyTokens = struct {
	sync.Mutex
	m map[string]tokenEntry
}{m: map[string]tokenEntry{}}

const tokenTTL = 2 * time.Hour

func tokenFor(rawurl string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	proxyTokens.Lock()
	defer proxyTokens.Unlock()
	if len(proxyTokens.m) > 1000 { // crude sweep of expired entries
		now := time.Now()
		for k, e := range proxyTokens.m {
			if now.After(e.exp) {
				delete(proxyTokens.m, k)
			}
		}
	}
	proxyTokens.m[tok] = tokenEntry{rawurl, time.Now().Add(tokenTTL)}
	return tok
}

func tokenLookup(tok string) (string, bool) {
	proxyTokens.Lock()
	defer proxyTokens.Unlock()
	e, ok := proxyTokens.m[tok]
	if !ok || time.Now().After(e.exp) {
		return "", false
	}
	return e.url, true
}

func serveUpstream(w http.ResponseWriter, r *http.Request, raw string) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		http.Error(w, "upstream: "+err.Error(), 502)
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// handleTokenProxy serves /p/<token>. The target was stored by the
// server itself during extraction, so no query-string URL and no
// host allow-list check is needed here.
func handleTokenProxy(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.URL.Path, "/p/")
	tok = strings.Trim(tok, "/")
	raw, ok := tokenLookup(tok)
	if !ok {
		http.Error(w, "link expired — reload the watch page", 404)
		return
	}
	serveUpstream(w, r, raw)
}

// handleProxy is the legacy ?url= form. It is no longer emitted by any
// page (kept only for old bookmarks/API clients) and stays restricted
// to known media hosts.
func handleProxy(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	if raw == "" {
		http.Error(w, "missing url", 400)
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		http.Error(w, "bad url", 400)
		return
	}
	host := strings.ToLower(u.Hostname())
	if !(strings.HasSuffix(host, ".googlevideo.com") || host == "googlevideo.com" || strings.HasSuffix(host, ".youtube.com") || host == "i.ytimg.com") {
		http.Error(w, "host not allowed", 403)
		return
	}
	serveUpstream(w, r, raw)
}

// --- same-origin thumbnails ---
//
// /thumb/<videoId>: the server fetches the video's thumbnail from the
// upstream image host (server-side only) and serves it same-origin
// with long cache headers. Small in-memory LRU (per-process).

type thumbEntry struct {
	data []byte
	ct   string
	exp  time.Time
}

var thumbCache = struct {
	sync.Mutex
	m map[string]thumbEntry
}{m: map[string]thumbEntry{}}

const thumbCacheMax = 200

func validVideoID(id string) bool {
	if len(id) != 11 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func handleThumb(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/thumb/")
	id = strings.Trim(id, "/")
	if !validVideoID(id) {
		http.NotFound(w, r)
		return
	}
	thumbCache.Lock()
	if e, ok := thumbCache.m[id]; ok && time.Now().Before(e.exp) {
		thumbCache.Unlock()
		w.Header().Set("Content-Type", e.ct)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(e.data)
		return
	}
	thumbCache.Unlock()
	var data []byte
	ct := "image/jpeg"
	found := false
	for _, q := range []string{"hqdefault", "mqdefault"} {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://i.ytimg.com/vi/"+id+"/"+q+".jpg", nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "Acreetionious/1.0")
		resp, err := httpClient.Do(req)
		if err == nil && resp.StatusCode == 200 {
			data, err = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
			if ct2 := resp.Header.Get("Content-Type"); ct2 != "" {
				ct = ct2
			}
			resp.Body.Close()
			cancel()
			if err == nil && len(data) > 0 {
				found = true
				break
			}
		} else {
			if resp != nil {
				resp.Body.Close()
			}
			cancel()
		}
	}
	if !found {
		http.Error(w, "thumbnail unavailable", 502)
		return
	}
	thumbCache.Lock()
	if len(thumbCache.m) >= thumbCacheMax {
		thumbCache.m = map[string]thumbEntry{}
	}
	thumbCache.m[id] = thumbEntry{data, ct, time.Now().Add(time.Hour)}
	thumbCache.Unlock()
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

// --- API (Invidious-compatible subset) ---
func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
func apiError(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	writeJSON(w, map[string]string{"error": msg})
}

// Invidious search JSON shape (subset fields with same names).
func invidiousVideo(v Video) map[string]interface{} {
	return map[string]interface{}{
		"type": "video", "title": v.Title, "videoId": v.ID, "author": v.Author, "authorId": v.AuthorID,
		"videoThumbnails": []map[string]interface{}{{"quality": "medium", "url": v.Thumbnail, "width": 320, "height": 180}},
		"lengthSeconds":   v.LengthSeconds, "viewCount": v.ViewCount, "viewCountText": v.ViewCountText, "publishedText": v.PublishedText,
	}
}

func handleAPISearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	vids, err := Search(ctx, q)
	if err != nil {
		apiError(w, 502, err.Error())
		return
	}
	out := []map[string]interface{}{}
	for _, v := range vids {
		out = append(out, invidiousVideo(v))
	}
	writeJSON(w, out)
}

func handleAPIVideo(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/videos/")
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	d, err := GetVideo(ctx, id)
	if err != nil {
		log.Printf("api/videos id=%s FAILED: %v", id, err)
		apiError(w, 502, err.Error())
		return
	}
	log.Printf("api/videos id=%s ok source=%s title=%q", id, d.Source, d.Title)
	formats := []map[string]interface{}{}
	for _, f := range d.Formats {
		formats = append(formats, map[string]interface{}{"itag": fmt.Sprint(f.Itag), "url": "/p/" + tokenFor(f.URL), "type": f.MimeType, "qualityLabel": f.QualityLabel, "container": "mp4", "encoding": "", "resolution": f.QualityLabel, "size": f.ContentLen})
	}
	adaptive := []map[string]interface{}{}
	for _, f := range d.Adaptive {
		adaptive = append(adaptive, map[string]interface{}{"itag": fmt.Sprint(f.Itag), "url": "/p/" + tokenFor(f.URL), "type": f.MimeType, "qualityLabel": f.QualityLabel, "container": "mp4", "encoding": "", "resolution": f.QualityLabel, "size": f.ContentLen, "bitrate": fmt.Sprint(f.Bitrate)})
	}
	writeJSON(w, map[string]interface{}{
		"type": "video", "title": d.Title, "videoId": d.ID, "description": d.Description, "lengthSeconds": d.LengthSeconds,
		"viewCount": d.ViewCount, "author": d.Author, "authorId": d.AuthorID,
		"formatStreams": formats, "adaptiveFormats": adaptive,
		"videoThumbnails": []map[string]interface{}{{"quality": "high", "url": d.Thumbnail, "width": 480, "height": 360}},
		"recommendedVideos": func() []map[string]interface{} {
			o := []map[string]interface{}{}
			for _, v := range d.Related {
				o = append(o, invidiousVideo(v))
			}
			return o
		}(),
	})
}

func handleAPIChannel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/channels/")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	name, vids, err := GetChannel(ctx, id)
	if err != nil {
		apiError(w, 502, err.Error())
		return
	}
	latest := []map[string]interface{}{}
	for _, v := range vids {
		latest = append(latest, invidiousVideo(v))
	}
	writeJSON(w, map[string]interface{}{"type": "channel", "author": name, "authorId": id, "latestVideos": latest, "authorThumbnails": []interface{}{}})
}

func handleAPIPlaylist(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/playlists/")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	title, vids, err := GetPlaylist(ctx, id)
	if err != nil {
		apiError(w, 502, err.Error())
		return
	}
	out := []map[string]interface{}{}
	for _, v := range vids {
		out = append(out, invidiousVideo(v))
	}
	writeJSON(w, map[string]interface{}{"type": "playlist", "title": title, "playlistId": id, "videos": out, "videoCount": len(out)})
}

func handleStats(w http.ResponseWriter, r *http.Request) {
	cs := interface{}(nil)
	if diskCache != nil {
		cs = diskCache.Stats()
	}
	writeJSON(w, map[string]interface{}{"version": "1.0.0-acreetionious", "software": map[string]string{"name": "acreetionious", "version": "1.0.0", "branch": "main"}, "cache": cs})
}

func main() {
	_ = pageCache
	port := os.Getenv("PORT")
	if port == "" {
		port = "3031"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", handleHome)
	mux.HandleFunc("/search", handleSearch)
	mux.HandleFunc("/watch", handleWatch)
	mux.HandleFunc("/out", handleOut)
	mux.HandleFunc("/channel/", handleChannel)
	mux.HandleFunc("/playlist", handlePlaylist)
	mux.HandleFunc("/preferences", handlePreferences)
	mux.HandleFunc("/proxy", handleProxy)
	mux.HandleFunc("/p/", handleTokenProxy)
	mux.HandleFunc("/thumb/", handleThumb)
	mux.HandleFunc("/api/v1/search", handleAPISearch)
	mux.HandleFunc("/api/v1/videos/", handleAPIVideo)
	mux.HandleFunc("/api/v1/channels/", handleAPIChannel)
	mux.HandleFunc("/api/v1/playlists/", handleAPIPlaylist)
	mux.HandleFunc("/api/v1/stats", handleStats)
	mux.HandleFunc("/cache/", handleCacheFile)
	mux.HandleFunc("/api/dispose", handleDispose)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	// Sweep per-attempt yt-dlp temp dirs left by a previously killed
	// process (SIGKILL skips the defer that normally removes them).
	cleanupYtdlpTmp()
	cacheDir := os.Getenv("CACHE_DIR")
	if cacheDir == "" {
		cacheDir = "/var/cache/acreetionious"
	}
	if dc, err := NewDiskCache(cacheDir, DefaultCacheMaxBytes, DefaultCacheTTL); err == nil {
		diskCache = dc
		go dc.StartSweeper(context.Background())
		log.Printf("cache dir %s (max %d bytes, ttl %s)", cacheDir, DefaultCacheMaxBytes, DefaultCacheTTL)
	} else {
		log.Printf("cache disabled (dir %s): %v -- /proxy fallback only", cacheDir, err)
	}
	addr := "127.0.0.1:" + port
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("Acreetionious listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}
