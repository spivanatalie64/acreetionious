# Issues to file at publication

Exact initial issue list for the GitHub repo. The maintainer files
these at publication (via the PC push route), each with the milestone
and labels below. Nothing here claims finished work is open, or open
work is finished — status notes say which is which.

---

### 1. Deploy Sprint 1 to usiso and verify in production
- **Milestone:** M1 — MVP replacement live on usiso · **Sprint:** 1
- **Labels:** `deployment`, `verification`
- **Body summary:** Install binary + systemd unit on usiso, switch the
  `invidious.acreetionos.org` nginx vhost `proxy_pass` to
  `127.0.0.1:3031`, keep `/opt/invidious` compose stopped-not-deleted
  for rollback. Verify live: home, a real search, a real watch page
  playing through `/cache/`, `/api/v1/stats`. Record production RSS.
  (Code is built and live-verified from the dev VM; production deploy
  is the remaining step.)

### 2. Innertube client rotation watch
- **Milestone:** M4 — Upstream resilience · **Sprint:** 4
- **Labels:** `upstream`, `maintenance`
- **Body summary:** YouTube retires client versions (ANDROID/IOS 19.x
  already return `400 Precondition check failed`). Track current
  working versions for the search/player fallback chains, bump them
  before they die, and note changes here. Current known-good
  (2026-12-02): search WEB 2.20240111.09.00, ANDROID 20.10.38;
  player ANDROID 20.10.38, ANDROID_VR 1.65.10, IOS 20.10.4.

### 3. PO-token / signatureCipher watch
- **Milestone:** M4 — Upstream resilience · **Sprint:** 4
- **Labels:** `upstream`, `research`
- **Body summary:** Some videos return only ciphered formats or
  require PO tokens (the job invidious-companion does). Acreetionious
  has no companion by design and shows an honest error for those.
  Watch how widespread this becomes; if it starts covering most
  public videos, evaluate options and document the decision here.

### 4. Cache: tune TTL and size from production hit-rate
- **Milestone:** M2 — Cache playback hardening · **Sprint:** 2
- **Labels:** `cache`, `performance`
- **Body summary:** Defaults ship at 10 min TTL / 2 GB / 3 concurrent
  downloads. Once production `/api/v1/stats` hit/miss data exists,
  tune them. Implemented already: reuse-before-download, in-flight
  dedup, corrupt-file eviction, refcounted disposal, LRU. This issue
  is tuning from real data, not building the mechanism.

### 5. Cache stress check: concurrent viewers + seek-while-downloading
- **Milestone:** M2 — Cache playback hardening · **Sprint:** 2
- **Labels:** `cache`, `verification`
- **Body summary:** Verify under load: two sessions on one video share
  one download; disposing one session never deletes under the other;
  seeking past the downloaded prefix behaves sanely; a lost dispose
  beacon is cleaned by the TTL sweeper.

### 6. API v1 subset gaps vs real Invidious
- **Milestone:** M3 — API compatibility · **Sprint:** 3
- **Labels:** `api`, `enhancement`
- **Body summary:** Current subset: search, videos, channels,
  playlists, stats. Diff field shapes against a real Invidious
  instance, list what common clients call that we miss (e.g. comments,
  search suggestions, channel playlists), and implement in priority
  order or explicitly document as out of scope.

### 7. Channel @handle resolution
- **Milestone:** M3 — API compatibility · **Sprint:** 3
- **Labels:** `enhancement`, `upstream`
- **Body summary:** `/channel/UC…` uses the browse endpoint;
  `/channel/@handle` currently falls back to searching the handle.
  Resolve handles properly (handle → channel ID) so handle pages show
  the channel's own videos, not search results.

### 8. Playlist pagination
- **Milestone:** M3 — API compatibility · **Sprint:** 3
- **Labels:** `enhancement`, `upstream`
- **Body summary:** Playlists currently return the first page of
  items from the browse response. Follow continuation tokens so long
  playlists show all videos, in the UI and `/api/v1/playlists/:id`.

### 9. Resource regression guard
- **Milestone:** M2 — Cache playback hardening · **Sprint:** 2
- **Labels:** `performance`, `ci`
- **Body summary:** Add a check (CI or a documented manual step) that
  builds the binary, runs it idle, and fails if RSS exceeds the
  budget (< 20 MB idle target, 64 MB systemd cap) or the binary gains
  a non-stdlib dependency. The resource budget is the product.

### 10. Search filters passthrough
- **Milestone:** M3 — API compatibility · **Sprint:** 3
- **Labels:** `enhancement`
- **Body summary:** Invidious search supports type/sort/duration/date
  filters (`sp` parameter). Pass filters through to Innertube search
  and expose them in the UI next to the results grid.
