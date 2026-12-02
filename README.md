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
but the binary itself**, hard-capped at 64 MB by its systemd unit.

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
| Hard cap (systemd `MemoryMax`) | 64 MB |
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
- **No placeholders.** If every client fails, pages say so honestly
  with the upstream error — results are never faked.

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
   the stream URL), the watch page falls back to the direct
   **`/proxy`** streaming endpoint, which forwards Range requests to
   googlevideo server-side. The watch page labels which path is in use.
6. Cache limits: **2 GB max with LRU eviction, max 3 concurrent
   downloads**, stale `.part` files cleaned on service start.
   Cache hits/misses/evictions are in `/api/v1/stats` and the logs.

## Routes

| Route | What |
|---|---|
| `/` | Home: search + live trending picks (honest error if upstream blocks) |
| `/search?q=` | Real search results grid: thumbnail, title, channel, views, length |
| `/watch?v=` | HTML5 player (cache path, `/proxy` fallback), title, channel, description, related |
| `/channel/UC…`, `/channel/@handle` | Channel pages |
| `/playlist?list=` | Playlist pages |
| `/preferences` | Preferences stub (no account DB — settings are session/URL only) |
| `/cache/<key>` | Cached playback file, Range-capable |
| `/api/dispose?key=&session=` | Dispose-on-leave beacon endpoint |
| `/proxy?url=` | Direct googlevideo streaming fallback (allow-listed hosts only) |
| `/api/v1/search`, `/api/v1/videos/:id`, `/api/v1/channels/:id`, `/api/v1/playlists/:id`, `/api/v1/stats` | Invidious-compatible JSON (subset, same field names) |

## Build & run

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o acreetionious .
PORT=3031 CACHE_DIR=/var/cache/acreetionious ./acreetionious
go test ./...
```

Environment: `PORT` (default `3031`, binds `127.0.0.1` only),
`CACHE_DIR` (default `/var/cache/acreetionious`), plus the standard
`GOMEMLIMIT` if you set it (the systemd unit sets 48 MiB).

## Deploy notes

- Install the binary to `/opt/acreetionious/acreetionious`, install
  `acreetionious.service`, `systemctl enable --now acreetionious`.
- nginx: point the existing `invidious.acreetionos.org` vhost's
  `proxy_pass` at `http://127.0.0.1:3031` (was the Docker-published
  Invidious port).
- Rollback: keep the old `/opt/invidious` compose **stopped, not
  deleted**; reverting is `proxy_pass` back + `docker compose up -d`.

## Known limitations

- **PO tokens / companion:** YouTube increasingly gates some videos
  behind PO (proof-of-origin) tokens and signature deciphering, which
  is what invidious-companion exists for. Acreetionious has no
  companion: videos whose formats come back ciphered or PO-gated from
  every client will show an honest "unavailable" error instead of
  playing. The muxed 360p format from the ANDROID client is the most
  resilient path and covers most public videos.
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
