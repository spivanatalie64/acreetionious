#!/usr/bin/env python3
"""Same-origin audit for Acreetionious pages (NOT shipped in the binary).

Fetches home/search/watch/channel from a running instance, extracts
every src/href/poster URL a browser would request, and reports:
  - any non-same-origin request URL
  - any banned filter-bait string in the raw HTML
Usage: python3 tools/check_same_origin.py [base_url] [watch_id] [channel_id]
"""
import re, sys, urllib.request, urllib.parse

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:3039"
WATCH = sys.argv[2] if len(sys.argv) > 2 else "dQw4w9WgXcQ"
CHAN = sys.argv[3] if len(sys.argv) > 3 else "UCSJ4gkVC6NrvII8umztf0Ow"
BANNED = ["googlevideo", "videoplayback", "ytimg", "youtube.com", "ggpht",
          "doubleclick", "googlesyndication", "google-analytics"]
PAGES = ["/", "/search?q=lofi", f"/watch?v={WATCH}", f"/channel/{CHAN}"]

def fetch(path):
    req = urllib.request.Request(BASE + path, headers={"User-Agent": "same-origin-audit"})
    with urllib.request.urlopen(req, timeout=180) as r:
        return r.read().decode("utf-8", "replace")

fail = 0
for p in PAGES:
    try:
        html = fetch(p)
    except Exception as e:
        print(f"{p}: FETCH FAILED {e}")
        fail += 1
        continue
    urls = re.findall(r'(?:src|href|poster)="([^"]+)"', html)
    external = []
    for u in urls:
        full = urllib.parse.urljoin(BASE, u)
        parsed = urllib.parse.urlparse(full)
        # mpv:// is a deliberate user-click external-player handoff (client-side
        # playback fallback), not a request the page makes.
        if parsed.scheme == "mpv":
            continue
        if parsed.netloc != urllib.parse.urlparse(BASE).netloc:
            external.append(u)
    bait = [b for b in BANNED if b in html]
    # description text may legitimately contain creator-typed links as
    # TEXT; bait check counts only occurrences inside src/href/poster.
    attr_bait = [b for b in BANNED if any(b in u for u in urls)]
    print(f"{p}: {len(urls)} request URLs, external={external or 'NONE'}, bait-in-request-URLs={attr_bait or 'NONE'}, bait-anywhere-in-html={bait or 'NONE'}")
    if external or attr_bait:
        fail += 1
print("RESULT:", "FAIL" if fail else "PASS — all requests same-origin")
sys.exit(1 if fail else 0)
