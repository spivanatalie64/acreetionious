<!-- LOGO: Natalie's cursive signature from acreetionos.org (logo.webp),
     original colors kept (white cursive, black, greys) with the red nebula
     glow recolored to purple, per her direction. -->
<p align="center">
  <img src="assets/logo-signature.png" alt="Acreetionious — Natalie's cursive signature logo" width="320">
</p>

<h1 align="center">Acreetionious</h1>

<p align="center">Brand palette: <strong>purple / black / grey</strong> — except the cursive signature/logo above, which keeps its original website colors with <strong>purple in place of red</strong></p>

<p align="center"><strong>Invidious too heavy? Too unreliable? We said "it's just too complicated" — so this just works.</strong></p>

A lightweight, single-binary replacement for Invidious with the same
familiar UI — search, watch pages, channels, playlists — at a tiny
fraction of the resources. One static Go binary, standard library only,
no database, no companion service, no JavaScript framework.

## Why

The Invidious stack this replaces (measured on the production server):

| Component | RSS |
|---|---|
| invidious (Crystal) | ~91 MB |
| invidious-companion | ~199 MB |
| postgres:14-alpine | ~25 MB |
| **Total** | **~315 MB** |

Acreetionious: **one binary, no Postgres, no companion, no runtime
but the binary itself**. The Go process typically uses single-digit
MB at idle and ~42 MB under real traffic; its systemd unit sets a
512 MB *ceiling* (`MemoryMax`, soft line `MemoryHigh` 128 MB) that
exists only so transient extraction children (yt-dlp, and Deno
during PO-token generation) are never killed mid-extraction — the
typical process size and the burst ceiling are different numbers,
and both are stated below.

**Production numbers (measured on usiso, 2026-12-02):** Acreetionious
went live at [invidious.acreetionos.org](https://invidious.acreetionos.org)
on 2026-12-02 at ~02:08 PT, replacing the Invidious stack above. The
old containers were stopped (not deleted — rollback is kept, and the
nginx vhosts are backed up on the server).

| State | Memory |
|---|---|
| At service start (idle) | ~2.4 MB |
| After real search + watch + cache traffic (`MemoryCurrent`) | ~42 MB |
| Peak (`MemoryPeak`) | ~44 MB |
| Unit soft line (`MemoryHigh`) | 128 MB |
| Unit hard ceiling (`MemoryMax`) — for extraction-child bursts, not the Go process | 512 MB |
| Local dev measurement, idle after live traffic | 17,412 KB (~17 MB) |
| Binary on disk | 6.0 MB |

Honest framing: that is roughly **1/8 to 1/18 of the old stack's
~315 MB**, depending on load — not 1/100 as a measured fact. ~1/100
was the design target that drove the architecture (one binary, no
database, no companion), and the production gap is stated here as
measured, not as hoped.

## How it works

- **Upstream:** YouTube Innertube (`youtubei/v1`) with a client
  fallback chain, because clients differ wildly in what they return:
  - Search: `WEB` first (real `videoRenderer` results), then
    `ANDROID 20.10.38` (`compactVideoRenderer`), then `TVHTML5`.
  - Player: `ANDROID 20.10.38` first — verified live to return
    playability `OK` with a direct muxed MP4 (itag 18, 360p) plus
    adaptive formats — then `ANDROID_VR`, then `IOS 20.10.4`
    (adaptive only), then `WEB` / `TVHTML5` / `WEB_EMBEDDED_PLAYER`.
  - Older client versions (ANDROID/IOS 19.x) are rejected by YouTube
    with `400 Precondition check failed`; WEB/TVHTML5 player calls
    currently return `UNPLAYABLE`. The chain exists for exactly this.
- **No placeholders.** If every tier fails, pages say so honestly
  with the upstream error — results are never faked.

### Playback tiers: "any video will run"

The design goal is universality: **any video YouTube serves publicly
without an account should play.** Resolution happens in three tiers:

1. **Innertube client chain** (fast, in-process): ANDROID 20.10.38 →
   ANDROID_VR → IOS 20.10.4 → VISIONOS → WEB → TVHTML5 →
   WEB_EMBEDDED_PLAYER. Every non-OK playability shape (UNPLAYABLE,
   ERROR, LOGIN_REQUIRED, age-gate…) continues the chain, and every
   attempt is logged with its raw status/reason.
2. **yt-dlp backstop** (the extraction engine): if the chain returns
   nothing playable — or only adaptive formats when a muxed file
   exists — Acreetionious execs `yt-dlp -j` on demand (no daemon,
   30s hard timeout per attempt; 120s for web-family attempts when
   the PO provider is configured, to fit cold token generation),
   rotating yt-dlp's own player
   clients (default → android → ios → web → tv) before giving up.
   The result is parsed into the same structs as tier 1, successful
   extractions are cached in memory for 10 minutes, and the
   download-to-cache → play → dispose machinery takes over unchanged.
   Bounds: at most `YTDLP_MAX_CONCURRENT` chains run at once (default
   2), concurrent requests for one ID share a single in-flight chain,
   failures are negatively cached for 2 minutes, and the caller's
   context bounds the rotation. Every attempt runs in its own process
   group with `TMPDIR`/`TEMP`/`TMP` pointing at a `CACHE_DIR/tmp/run-*`
   directory on disk (never the unit's `PrivateTmp` tmpfs), which is
   removed after the attempt even when the child was killed: the
   official PyInstaller yt-dlp binary unpacks `_MEI*` into TMPDIR and
   leaves it behind on a kill, which used to fill the private tmpfs,
   spill into zram swap, and get the cgroup OOM-killed when the host's
   hourly `swapoff` charged it back.
   **yt-dlp is a server-side runtime dependency**: install it
   alongside the service (e.g. `/usr/local/bin/yt-dlp`, the official
   standalone binary), or set `YTDLP_PATH` to its location. It is
   never bundled into the Go binary.
   **PO tokens (optional):** with the bgutil PO Token provider
   installed (`tools/install-pot.sh`; script mode under Deno, no
   persistent server), every yt-dlp call can generate proof-of-origin
   tokens on demand — set `YTDLP_PLUGIN_DIR`, `POT_SCRIPT_PATH`,
   and `DENO_PATH` (see `docs/PO_TOKEN.md`). Deno also powers
   yt-dlp's built-in JS-challenge solver. Honest scope, measured on
   a bot-walled IP and stated in full in `docs/PO_TOKEN.md`: PO
   removes token gating, but it does **not** bypass an IP-level
   `LOGIN_REQUIRED` bot wall (the provider's own docs say cookies
   are additionally needed there); on such an IP, success still
   fluctuates per client/video/minute.
3. **Public Invidious API (third tier, OFF by default):** with
   `ACREETIONIOUS_FALLBACK_API=1`, a video both tiers failed on is
   requested from a public Invidious instance's `/api/v1/videos/:id`
   (`ACREETIONIOUS_FALLBACK_INSTANCE`, default `https://yewtu.be`)
   and its format streams are used through the same cache/proxy
   machinery. Tradeoff: that instance sees the video ID and this
   server's IP, its reliability/logging are outside our control, and
   its URLs expire — which is why it is flagged, off by default, and
   last. It is **not** set in the shipped systemd unit.

**The honest boundary of "any video":** members-only, paid, private,
and login-required (including age-gated) content cannot play anywhere
without that account — no cookies are used, by design. When a video
falls in one of those classes, the error page names the class
(age-gate, login-required, private, paid/members-only, or a YouTube
bot check) taken from the extractor's own error, instead of a generic
"unavailable".

### Adblocker-proof by design

An Acreetionious page makes **zero third-party requests** and
contains **zero filter-bait strings**, so common filter lists
(EasyList / uBlock defaults) have nothing to match:

- Video plays from same-origin cache URLs; direct-stream fallback
  links are **opaque token URLs** (`/p/<random-token>`) — the real
  upstream URL is stored server-side only and never appears in HTML,
  so strings filter lists match on (upstream media hostnames,
  `videoplayback`, …) never occur in any emitted page or URL.
- Thumbnails are served same-origin from **`/thumb/<videoId>`** (the
  server fetches them from the upstream image host; browsers never
  contact it), with long cache headers and a small in-memory cache.
- CSS/JS are inline; no webfonts, no CDN, no analytics. The only
  third-party embed is the opt-in click-to-load YouTube fallback on a
  failed watch page (see "Client-side playback fallback") — nothing is
  requested from Google until the visitor clicks it.
- No URL path or query segment uses bait words (ad, track, pixel,
  analytics, …).
- The JSON API (`/api/v1/…`) is a data API, not a page load: its
  fields may carry canonical metadata for Invidious compatibility,
  but the HTML UI never loads anything from those fields — every
  resource a browser fetches for a page is same-origin.
- Verified by `tools/check_same_origin.py` (audits the request URLs
  of home/search/watch/channel pages) and by a Go test asserting no
  banned hostname/bait strings appear in rendered templates.

### Playback: download-to-cache, play locally, dispose on leave

1. Opening `/watch?v=…` starts a **background download** of the chosen
   muxed format into the on-disk cache (`CACHE_DIR`, default
   `/var/cache/acreetionious`), keyed by `videoId_itag`, written to a
   `.part` file and atomically renamed when complete, with a JSON
   sidecar recording expected size/content type.
2. **Reuse before download:** every request first checks the disk
   (disk is truth; the in-memory index is reconciled with disk at
   startup and on each request). A complete, sane file (non-zero,
   sidecar size matches, not expired) is **reused — no second
   download**. An in-progress `.part` download is **joined**, never
   duplicated. A stale/truncated/size-mismatched file is **evicted
   and re-downloaded**, never served as complete.
3. The browser plays from the local **`/cache/<key>`** endpoint via a
   plain HTML5 `<video>` player. The endpoint uses
   `http.ServeContent`, so **HTTP Range / seeking works**. While a
   download is still in progress it serves a snapshot of the bytes
   downloaded so far, so playback can start early; ranges past the
   downloaded prefix wait for more data.
4. **Disposal:** the watch page sends `navigator.sendBeacon()` to
   `/api/dispose` on `pagehide`/`beforeunload`. The server deletes the
   file **only when the last viewer session leaves** (sessions are
   refcounted — a file is never deleted out from under a playing
   viewer). Fallback: a sweeper deletes unreferenced files **10
   minutes after last access**, in case the beacon is lost.
5. **Fallback:** if the cache download fails (e.g. upstream blocks
   the stream URL), the watch page falls back to direct streaming via
   an opaque **`/p/<token>`** URL (the legacy `/proxy?url=` form is
   kept for old clients only and is no longer emitted by pages). The
   watch page labels which path is in use.
6. Cache limits: **2 GB max with LRU eviction, max 3 concurrent
   downloads**, stale `.part` files cleaned on service start.
   Cache hits/misses/evictions are in `/api/v1/stats` and the logs.

### Client-side playback fallback (bot-walled videos)

When the server cannot extract a video — YouTube's IP-level login/bot
wall (`LOGIN_REQUIRED`, "Sign in to confirm you're not a bot" on every
Innertube and yt-dlp client) or no playable formats — `/watch` still
renders a watch-shaped page: same-origin `/thumb/<id>`, title/author
from YouTube's public oEmbed endpoint (not gated by the player login
wall), the honest error, and three user-click ways to play over the
visitor's own connection:

- **Play in MPV** — `mpv://watch?v=<id>` (optional `&t=<seconds>`).
  Needs a per-machine handler for `x-scheme-handler/mpv`; MPV's
  built-in yt-dlp hook then streams from youtube.com using the client's
  IP. Handler recipe (Linux desktop):

  ```sh
  mkdir -p ~/.local/bin ~/.local/share/applications
  cat > ~/.local/bin/mpv-open <<'SH'
  #!/usr/bin/env bash
  set -euo pipefail
  uri="${1:?usage: mpv-open mpv://watch?v=<id>[&t=<sec>]}"
  rest="${uri#mpv://}"
  case "$rest" in watch\?*) qs="${rest#watch\?}" ;; *\?*) qs="${rest#*\?}" ;; *) qs="v=$rest" ;; esac
  id=""; t=""
  IFS='&' read -r -a parts <<< "$qs"
  for kv in "${parts[@]}"; do case "$kv" in v=*) id="${kv#v=}" ;; t=*) t="${kv#t=}" ;; esac; done
  [[ "$id" =~ ^[A-Za-z0-9_-]{11}$ ]] || { echo "mpv-open: bad video id" >&2; exit 2; }
  args=(); [[ "$t" =~ ^[0-9]+$ ]] && args+=("--start=$t")
  exec mpv "${args[@]}" "https://www.youtube.com/watch?v=$id"
  SH
  chmod +x ~/.local/bin/mpv-open
  printf '[Desktop Entry]\nType=Application\nName=MPV (Invidious)\nExec=%s/.local/bin/mpv-open %%u\nMimeType=x-scheme-handler/mpv;\nNoDisplay=true\nTerminal=false\n' "$HOME" \
    > ~/.local/share/applications/mpv-ytdl.desktop
  xdg-mime default mpv-ytdl.desktop x-scheme-handler/mpv
  ```

- **Open on YouTube** — `/out?v=<id>` redirects (302) to the canonical
  watch URL, keeping emitted HTML same-origin with no filter-bait
  strings; the browser contacts YouTube only on the click.
- **Load YouTube embed** — a click-to-load `<iframe>` from
  `youtube-nocookie.com/embed/<id>`; nothing is requested from Google
  until the visitor clicks (which of course sends their IP/cookies
  there). Requires the page's CSP `frame-src` to allow
  `https://www.youtube.com https://www.youtube-nocookie.com`; the
  deployed zone-wide Cloudflare CSP currently does not, so this one
  needs that rule fixed to render. The MPV link needs no CSP change.

Successful watch pages also carry the `Play in MPV` / `Open on YouTube`
links under the player. All three only ever fire on a user click; the
server extraction tiers and `/api/v1` responses are unchanged.

## Routes

| Route | What |
|---|---|
| `/` | Home: search + live trending picks (honest error if upstream blocks) |
| `/search?q=` | Real search results grid: thumbnail, title, channel, views, length |
| `/watch?v=` | HTML5 player (cache path, `/proxy` fallback), title, channel, description, related; client-side MPV/YouTube fallback when server extraction fails |
| `/out?v=` | Same-origin click-through redirect to the canonical YouTube watch URL (client playback fallback) |
| `/channel/UC…`, `/channel/@handle` | Channel pages |
| `/playlist?list=` | Playlist pages |
| `/preferences` | Preferences stub (no account DB — settings are session/URL only) |
| `/cache/<key>` | Cached playback file, Range-capable |
| `/api/dispose?key=&session=` | Dispose-on-leave beacon endpoint |
| `/p/<token>` | Opaque token stream URL (direct-stream fallback; target stored server-side) |
| `/thumb/<videoId>` | Same-origin thumbnail proxy (server-side fetch, in-memory cache) |
| `/proxy?url=` | Legacy direct streaming fallback (allow-listed hosts only; no longer emitted by pages) |
| `/api/v1/search`, `/api/v1/videos/:id`, `/api/v1/channels/:id`, `/api/v1/playlists/:id`, `/api/v1/stats` | Invidious-compatible JSON (subset, same field names) |

## Build & run

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o acreetionious .
PORT=3031 CACHE_DIR=/var/cache/acreetionious ./acreetionious
go test ./...
```

Environment: `PORT` (default `3031`, binds `127.0.0.1` only),
`CACHE_DIR` (default `/var/cache/acreetionious`), `YTDLP_PATH`
(yt-dlp binary for the tier-2 backstop; default: `yt-dlp` from
PATH), `YTDLP_MAX_CONCURRENT` (tier-2 chain concurrency cap, default
2, range 1–8), `ACREETIONIOUS_FALLBACK_API` (tier-3 Invidious API fallback;
unset/OFF by default), `ACREETIONIOUS_FALLBACK_INSTANCE` (default
`https://yewtu.be`), plus the standard `GOMEMLIMIT` if you set it
(the systemd unit sets 48 MiB).

Runtime dependency for tier 2: **yt-dlp** — install the official
standalone binary on the server, e.g.
`sudo curl -L https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp -o /usr/local/bin/yt-dlp && sudo chmod +x /usr/local/bin/yt-dlp`.
Without it, tier 1 still works and tier 2 is skipped with a log line.

Per-request diagnosis: the server log records every player attempt
(`player id=… client=… status=… reason=…`), which tier served each
watch/API request (`watch id=… ok source=innertube:ANDROID` /
`source=ytdlp:android` / `source=invidious-fallback`), and every
failure with its classification.

## Deploy notes

- Install the binary to `/opt/acreetionious/acreetionious`, install
  `acreetionious.service`, `systemctl enable --now acreetionious`.
- The unit sets `MemorySwapMax=0` (this service never swaps, so a host
  `swapoff` cannot charge swapped pages back to its 512 MB cgroup) and
  `OOMPolicy=continue` (a killed extraction child must not stop the
  front-end), with `TMPDIR=/var/cache/acreetionious/tmp` as the default
  for children.
- nginx: point the existing `invidious.acreetionos.org` vhost's
  `proxy_pass` at `http://127.0.0.1:3031` (was the Docker-published
  Invidious port).
- Rollback: keep the old `/opt/invidious` compose **stopped, not
  deleted**; reverting is `proxy_pass` back + `docker compose up -d`.

## Known limitations

- **PO tokens / bot checks:** YouTube increasingly gates playback
  behind PO (proof-of-origin) tokens, signature deciphering, and
  IP-based bot checks. Acreetionious has no companion; instead the
  yt-dlp backstop (tier 2) absorbs most of this, because yt-dlp
  tracks YouTube's changes upstream. What still cannot play: videos
  behind an account wall (members/paid/private/age-gated — named as
  such on the error page), and anything YouTube refuses to serve to
  the server's IP at all (a bot-walled datacenter IP will see
  login-required bot-check errors across every tier; the fix there
  is the IP, not the code).
- Adaptive formats are separate audio/video streams; the plain
  `<video>` player uses the muxed format. Adaptive URLs are exposed
  on the watch page and via the API for players that mux client-side.
- No accounts, subscriptions, playlists-of-your-own, or watch history
  — there is deliberately no database. Preferences are a stub page.
- Search/home depend on YouTube not blocking the server's IP; a
  datacenter IP that gets bot-walled will see honest error pages.

## License

Apache-2.0. A public template in the AcreetionOS tradition: free
forever, no money, no user data.
