# Acreetionious — Project Plan

Milestones and sprints for the public GitHub repo. This file is the
source the parent maintainer files the actual GitHub milestones,
issues, and project board from at publication.

## Milestones

### M1 — MVP replacement live on usiso
Acreetionious replaces Invidious in production: real search, real
watch pages with playable video, Invidious-shaped UI, nginx switched
over, old compose kept stopped-not-deleted for rollback.

### M2 — Cache playback hardening
The download-to-cache / play-locally / dispose-on-leave flow is
robust under real use: reuse-before-download, in-flight dedup,
refcounted disposal, TTL sweeper, LRU cap, concurrency cap.

### M3 — API compatibility
The `/api/v1/*` subset covers what common Invidious clients actually
call, with field shapes verified against real Invidious responses.

### M4 — Upstream resilience / client rotation
Innertube client versions rotate before YouTube retires them; PO-token
and cipher developments are watched; breakage is detected by checks,
not by users.

## Sprints

### Sprint 1 — Build + replace + verify (M1)
Deliverables:
- [x] Single static Go binary, stdlib only, Invidious-shaped UI
      (home/search/watch/channel/playlist/preferences)
- [x] Real upstream content: client fallback chain (search WEB →
      ANDROID → TVHTML5; player ANDROID → ANDROID_VR → IOS → …),
      verified live with real results and a real googlevideo stream
- [x] `/proxy` Range streaming fallback
- [x] Unit tests for parsers + cache; `go vet` clean
- [x] Deploy to usiso, nginx `proxy_pass` → `127.0.0.1:3031`
      (done 2026-12-02 ~02:08 PT; old compose stopped-not-deleted)
- [x] Production verification: search + watch a real video end-to-end
      on the server, measure RSS under the systemd unit
      (~42 MB after real traffic, peak ~44 MB, cap 64 MB)

### Sprint 2 — Cache dispose/reuse polish (M2)
Deliverables:
- [x] Background cache download, `.part` + atomic rename, sidecar
- [x] Reuse check before download (disk is truth, reconciled index)
- [x] Refcounted dispose via `sendBeacon`, TTL sweeper fallback
- [ ] Tune TTL / cache size from production hit-rate in `/api/v1/stats`
- [ ] Stress check: concurrent viewers of the same video, seek while
      downloading, beacon-lost cleanup

### Sprint 3 — API + channels/playlists completeness (M3)
Deliverables:
- [ ] Verify `/api/v1/*` shapes against a real Invidious instance
- [ ] Channel `@handle` resolution without the search workaround
- [ ] Playlist pagination (continuation tokens)
- [ ] Search filters (type / sort / duration) passthrough

### Sprint 4 — Resilience drills (M4)
Deliverables:
- [ ] Scheduled upstream smoke check (search + player) with alerting
- [ ] Client-version rotation playbook documented and rehearsed
- [ ] PO-token / signatureCipher watch: evaluate options, document
      the decision (no companion by design unless that changes)

## Working rules
- Every PR: tests pass, RSS impact stated, no secrets (see PR template).
- Resource budget is a feature: the Go process idles at < 20 MB RSS.
  The unit ceiling (`MemoryHigh=128M` / `MemoryMax=512M`) is burst
  headroom for transient yt-dlp/Deno extraction children only — a
  change that grows the *Go process's* typical footprint does not
  merge. (Updated 2026-12-02: at the original `MemoryMax=64M`,
  in-service yt-dlp children were cgroup-OOM-killed mid-extraction.)
- Honest failures over fake data, always.
