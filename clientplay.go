package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"
)

// --- client-side playback fallback ---
//
// Why: on 2026-12-27 YouTube's IP-level login wall returned LOGIN_REQUIRED
// ("Sign in to confirm you're not a bot") for every Innertube client and
// every yt-dlp client on both of usiso's egress paths (Riseup VPN SOCKS and
// direct). The server cannot extract those streams, but the visitor's own
// machine can: MPV's built-in yt-dlp hook and any browser's YouTube embed
// stream straight from youtube.com over the client's IP. So a failed watch
// extraction still renders a watch-shaped page offering:
//   - Play in MPV via the mpv://watch?v=<id>[&t=<sec>] custom URI (needs a
//     per-machine x-scheme-handler/mpv handler; recipe in README);
//   - Open on YouTube (a plain link, no CSP dependency);
//   - an opt-in click-to-load youtube-nocookie.com embed iframe. It is
//     click-to-load because loading it contacts Google with the visitor's
//     IP; and it currently needs the Cloudflare zone CSP to allow frame-src
//     for youtube.com / youtube-nocookie.com before a browser renders it
//     (the links keep working either way).
//
// Title/author for the fallback come from YouTube's public oEmbed endpoint,
// which is not behind the player login wall (verified through usiso's
// proxy 2026-12-27: AOaLcLb3pEw returned its title/author while the player
// endpoint returned LOGIN_REQUIRED).

// oembedEndpoint is a var so tests can point it at httptest.
var oembedEndpoint = "https://www.youtube.com/oembed"

type oembedData struct {
	Title      string `json:"title"`
	AuthorName string `json:"author_name"`
}

func parseOEmbed(data []byte) (title, author string) {
	var o oembedData
	if err := json.Unmarshal(data, &o); err != nil {
		return "", ""
	}
	return o.Title, o.AuthorName
}

// fetchOEmbed asks YouTube's public oEmbed endpoint for title/author.
// Bounded to 4s and the caller's context: the fallback page must render
// even when upstream is slow, and it degrades quietly to "Video <id>"
// when oEmbed is unreachable.
func fetchOEmbed(ctx context.Context, id string) (title, author string) {
	if !validVideoID(id) {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	q := url.Values{}
	q.Set("url", "https://www.youtube.com/watch?v="+id)
	q.Set("format", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, oembedEndpoint+"?"+q.Encode(), nil)
	if err != nil {
		return "", ""
	}
	req.Header.Set("User-Agent", "Acreetionious/1.0")
	resp, err := httpClient.Do(req)
	if err != nil {
		log.Printf("oembed id=%s: %v", id, err)
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("oembed id=%s: HTTP %d", id, resp.StatusCode)
		return "", ""
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return "", ""
	}
	return parseOEmbed(data)
}

// clientLinksHTML renders the client-side player links for a validated ID.
// They are plain anchors: the mpv:// URI only reaches MPV where the user
// registered a handler, and the YouTube link goes through the same-origin
// /out redirect (see handleOut) so emitted HTML stays free of third-party
// URLs and filter-bait strings. The ID is validated again here because it
// is interpolated into a URI.
func clientLinksHTML(id string) string {
	if !validVideoID(id) {
		return ""
	}
	return fmt.Sprintf(`<p class="clientlinks">Also play client-side: <a href="mpv://watch?v=%s">Play in MPV</a> &middot; <a href="/out?v=%s" target="_blank" rel="noopener noreferrer">Open on YouTube</a></p>`, id, id)
}

// clientFallbackHTML renders the failure-path block: the links plus the
// click-to-load embed. The iframe is created by the click handler, never
// in the initial HTML, so a visitor who does not want Google contacted
// sends them nothing. %q quotes the already-validated ID into the script;
// the inline script follows the existing watch-page dispose pattern (the
// site's CSP allows 'unsafe-inline' scripts).
func clientFallbackHTML(id string) string {
	if !validVideoID(id) {
		return ""
	}
	return clientLinksHTML(id) + fmt.Sprintf(`<div class="clientplay">
<p style="color:var(--muted)">Your own machine can still play this directly from YouTube: click <em>Play in MPV</em> if you have the <code>mpv://</code> handler installed, or load YouTube's embedded player below (that contacts Google from your browser with your IP).</p>
<button type="button" class="linkbtn" id="ytembed-btn">Load YouTube embed</button>
<div id="ytembed"></div>
<script>
(function(){var id=%q;var b=document.getElementById('ytembed-btn');if(!b)return;
b.addEventListener('click',function(){
var f=document.createElement('iframe');
f.src='https://www.youtube-nocookie.com/embed/'+encodeURIComponent(id)+'?autoplay=1&rel=0';
f.width='100%%';f.height='480';f.style.border='0';
f.allow='autoplay; fullscreen; encrypted-media; picture-in-picture';
f.setAttribute('allowfullscreen','');
f.referrerPolicy='no-referrer';
document.getElementById('ytembed').appendChild(f);
b.disabled=true;b.textContent='YouTube embed loaded (streaming directly in your browser)';
});})();
</script>
</div>`, id)
}

// renderWatchFallback is the watch-page failure path. It keeps the page
// watch-shaped (thumbnail, title/author via oEmbed, honest error) instead
// of a bare error box, and offers the client-side players. An invalid ID
// falls straight through to the generic error page — no links or embed
// are emitted for garbage input.
func renderWatchFallback(w http.ResponseWriter, r *http.Request, id, errMsg string) {
	if !validVideoID(id) {
		errorPage(w, "Video unavailable", errMsg)
		return
	}
	title, author := fetchOEmbed(r.Context(), id)
	pageTitle := title
	if pageTitle == "" {
		pageTitle = "Video " + id
	}
	meta := ""
	if author != "" {
		meta = fmt.Sprintf(`<p style="color:var(--muted)">%s</p>`, esc(author))
	}
	body := fmt.Sprintf(`<img src="/thumb/%s" alt="" style="width:100%%;max-height:420px;object-fit:contain;background:#000;border-radius:8px"><h1>%s</h1>%s<div class="error"><p>%s</p><p>Server-side extraction could not play this video (YouTube login/bot wall or no playable formats). This is reported honestly rather than filled with placeholder results.</p></div>%s`,
		esc(id), esc(pageTitle), meta, esc(errMsg), clientFallbackHTML(id))
	page(w, pageTitle, body, nil)
}
