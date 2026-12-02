# Acreetionious — Build Log

Live build log for Acreetionious (lightweight Invidious replacement).
Watched by Natalie: PC terminal + phone TTY (tmux on usiso) tail copies of this file.

- 2026-12-02 ~02:02 PST — watch setup started (sync loop, PC terminal, server tmux leg load-guarded).

## Subagent build entries (retroactive summary, appended 02:03)

- ~01:53 — Go 1.23.4 installed to ~/workspace/tools/go (VM had no Go).
- ~01:54 — Repo skeleton: go.mod, Apache-2.0 LICENSE, .gitignore.
- ~01:54 — youtube.go written: Innertube parsers (videoRenderer/compactVideoRenderer, player streamingData), ytInitialData extractor.
- ~01:54 — main.go written: Invidious-shaped UI (home/search/watch/channel/playlist/preferences), /proxy Range streaming, /api/v1/* subset.
- ~01:55 — Live upstream matrix (Python probes): search WEB + ANDROID 20.10.38 work with real results; player ANDROID 20.10.38 = OK muxed itag 18 direct URL + adaptive, ANDROID_VR OK, IOS 20.10.4 OK adaptive; WEB/TVHTML5 player UNPLAYABLE; 19.x clients 400. googlevideo Range fetch verified 206 video/mp4, valid MP4 header.
- ~01:56 — cache.go written: background download, .part + atomic rename, sidecar, reuse-before-download sanity check, in-flight dedup, refcounted sessions, TTL sweeper, 2GB LRU, max 3 concurrent, hits/misses stats.
- ~01:56 — youtube.go patched to verified client fallback chains; main.go patched for cache playback (/cache/<key> ServeContent Range, sendBeacon dispose, /api/dispose, stats).
- ~01:57 — Tests written: youtube_test.go + testdata fixtures, cache_test.go (hit/no-second-download, corrupt eviction, refcount dispose, TTL sweep, dedup).
- ~01:58 — acreetionious.service (MemoryMax=64M, CacheDirectory) + README.md with tagline (cleaned): "Invidious too heavy? Too unreliable? We said 'it's just too complicated' — so this just works."
- ~01:58 — GitHub prep: docs/PROJECT_PLAN.md (M1-M4, Sprints 1-4), docs/ISSUES_TO_FILE.md (10 issues), .github/ISSUE_TEMPLATE/*, .github/PULL_REQUEST_TEMPLATE.md.
- ~01:59 — go test deadlock found in cache Ensure (double mutex lock), fixed. go vet clean, go test PASS.
- ~01:59 — Static binary built: 6.0 MB. Local run: home 200 with real trending, idle RSS 16,792 KB.
- ~02:00 — Branding: README logo block reserved (assets/logo.svg placeholder drop-in, no substitute invented); UI wordmark in local script font stack (no CDN).
- ~02:00 — Palette: green -> red/black/grey -> signature exception -> FINAL global ruling: purple/black/grey everywhere, no red. Accent #b388ff, strong #8e24aa, black bg, grey panels. Signature keeps its colors with purple in place of red.
- ~02:01 — Live through binary: /search and /api/v1/search return real results (Lofi Girl, real IDs); watch page real title, Playback path: cache.
- ~02:01 — Bug fixed: background download used request context (died with page load) -> detached context.
- ~02:02 — Bug fixed: 15s API client timeout killed downloads -> dedicated no-total-timeout download client + failure logging.
- ~02:02 — Remaining issue: single long GET from this VM dies with "unexpected EOF" (~4s, egress proxy). Testing chunked Range download next.
- 02:03 — BUILD-LOG.md adopted by the build (parent created it for the watch setup); retroactive summary appended; live entries follow from here.
WATCH-TEST 100342 acreetionious-propagation-check
- 02:03 — Chunked Range test (Python): first 1 MB chunk also cut (IncompleteRead at 382,965 bytes). Conclusion: connections through this VM's egress proxy are cut mid-stream, but Range requests resume cleanly — implementing a resumable downloader (append partial bytes, re-request from offset, until Content-Range total reached).
- 02:04 — Resumable downloader implemented in cache.go (fetchFromURL: Range resume loop, total from Content-Range, 200 fallback). Tests pass, vet clean, binary rebuilt.
- 2026-12-02 ~02:05 PST — WATCH is live: this log syncs to Natalie's PC (visible Alacritty window "Watch: Acreetionious build", verified with a test line) every ~15s. Phone/TTY leg (tmux acreetionious/build-log on usiso) is LOAD-GUARDED: usiso load1 was ~16 (>10), so it waits and auto-starts when load drops to <=10 — sync loop retries every ~60s.
- 02:05 — Resumable download VERIFIED live: full video dQw4w9WgXcQ cached complete, 11,829,048 bytes in ~8s, sidecar size exact. /cache Range: 206 head+tail, ftyp valid. Second watch = cache HIT (hits 1 / misses 1). Dispose: file survived first session's dispose, deleted on last session's dispose. RSS idle 17,412 KB.
- 02:05 — Channel UC browse found broken: ANDROID browse = 400; WEB browse = 200 but uses new lockupViewModel (31 videos). Adding lockupViewModel parser + switching channel/playlist browse to WEB client.
- 02:06 — lockupViewModel parser added; channel/playlist browse switched to WEB client. One build break (parser inserted into the player related-videos walk) found and fixed. Tests pass, vet clean, rebuilt.
- 02:06 — Live re-verify: /channel/UCSJ4gkVC6NrvII8umztf0Ow (Lofi Girl) now returns 30 real video cards. /playlist returns real first-page items (pagination = filed issue #8). /api/v1/videos/<id> returns real 51 KB JSON.
- 02:07 — Final local measurements: binary 6.0 MB static; idle RSS 17,412 KB (~17 MB) after live traffic; baseline it replaces is ~315 MB RSS total.
- 02:07 — Secret scrub done: no passwords/tokens/server config in repo (only the public Innertube web key that ships in every youtube.com page, commented as such). git init + initial commit 5aeb99e (local only, no push — push goes via the PC route at publication). Binary is gitignored.
- 02:08 — Build complete. Local test server stopped. Parent handles: GitHub repo creation/push, logo.svg drop-in replacement, usiso deployment + production verification.
02:07 DEPLOY (parent): build verified locally (RSS ~17MB vs ~315MB baseline). Starting server deployment to usiso: install binary + systemd service on test port 3031, live-verify search/watch/cache on server, THEN switch nginx and stop old Invidious containers.
02:07 DEPLOY: acreetionious.service ACTIVE on usiso, port 3031, Memory 2.4M at start (cap 64M). Home page 200. Now live-verifying real search + watch + cache on the server connection.
02:08 DEPLOY-VERIFY: server search WORKS (real IDs). First watch test (jNQXAC9IVRw, "Me at the zoo") returned "Video unavailable" on the server -- NOT switching nginx until watch is proven on usiso. Diagnosing: other video IDs + service logs.
02:09 DEPLOY-VERIFY PASSED on usiso: watch page for dQw4w9WgXcQ served real title, background download cached the full 12M mp4 (11,829,048 bytes, same size as VM test), service memory ~37M under load / cap 64M. Note: some videos (2 of 4 sampled) return honest "unavailable" from YouTube's client gating -- search and popular-video playback work. Proceeding to nginx cutover; old Invidious kept for rollback.
02:10 CUTOVER: cache Range playback verified (206, valid mp4). Backing up nginx vhosts, switching all three invidious domains to Acreetionious (127.0.0.1:3031), removing the old green-CSS sub_filter injection, reloading nginx, then stopping (not deleting) the 3 old Invidious containers.
02:11 REPLACEMENT COMPLETE: all 3 old Invidious containers STOPPED (not deleted, rollback intact, nginx backups at /etc/nginx/backup/*.bak-20261202-020830-acreetionious). Public https://invidious.acreetionos.org verified from the public internet path: 200, "Home - Acreetionious". Service memory ~42M current after test traffic (peak 44M, cap 64M) vs ~315M for the old 3-container stack.
- 02:12 — Publication started (Natalie: "Yes, publish it anyway", 02:09 PT): committing signature logo, production numbers go on feature/1.01-production-numbers for the initial PR.
- 02:13 — Production numbers recorded in README from the live usiso deployment (~42 MB after real traffic, peak ~44 MB, cap 64 MB vs ~315 MB old stack; framed honestly as ~1/8–1/18, not 1/100). Sprint 1 deploy + verification boxes checked in PROJECT_PLAN. This commit goes on feature/1.01-production-numbers for the initial PR.
- 02:14 — GitHub repo created: https://github.com/spivanatalie64/acreetionious (public, her tagline as description). Pushing history via her PC route next.
- 02:16 — PR #11 merge conflict in BUILD-LOG.md resolved (both log entries kept); feature branch re-pushed via PC, PR merged after re-check.
