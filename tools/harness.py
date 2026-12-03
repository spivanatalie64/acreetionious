#!/usr/bin/env python3
"""Playability harness for Acreetionious (NOT shipped in the binary).

For each video ID, tries every Innertube client in CLIENTS against
youtubei/v1/player and records: playability status/reason, whether a
muxed format with a direct URL comes back, and adaptive format count.

Usage: python3 tools/harness.py [videoId ...]
With no args, uses the default set: top search/trending IDs captured
2026-12-02 + the known-failing IDs + dQw4w9WgXcQ control.

Results are VM-egress-path results; usiso's direct connection may differ.
Output: JSON lines to stdout + a summary table on stderr.
"""
import concurrent.futures, json, sys, urllib.request

KEY = "AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8"  # public web key from youtube.com pages
WEB_UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

def C(name, client, ua=""):
    return {"name": name, "client": client, "ua": ua or WEB_UA}

CLIENTS = [
    # --- current production chain ---
    C("ANDROID", {"clientName":"ANDROID","clientVersion":"20.10.38","androidSdkVersion":30,"osName":"Android","osVersion":"11","hl":"en","gl":"US"}, "com.google.android.youtube/20.10.38 (Linux; U; Android 11) gzip"),
    C("ANDROID_VR", {"clientName":"ANDROID_VR","clientVersion":"1.65.10","deviceMake":"Oculus","deviceModel":"Quest 3","androidSdkVersion":32,"osName":"Android","osVersion":"12L","hl":"en","gl":"US"}, "Mozilla/5.0 (Linux; Android 12L; Quest 3)"),
    C("IOS", {"clientName":"IOS","clientVersion":"20.10.4","deviceMake":"Apple","deviceModel":"iPhone16,2","osName":"iPhone","osVersion":"17.5.1.21F90","hl":"en","gl":"US"}, "com.google.ios.youtube/20.10.4 (iPhone16,2; U; CPU iOS 17_5_1 like Mac OS X)"),
    C("WEB", {"clientName":"WEB","clientVersion":"2.20240111.09.00","hl":"en","gl":"US"}),
    C("TVHTML5", {"clientName":"TVHTML5","clientVersion":"7.20230405.08.01","hl":"en","gl":"US"}),
    C("WEB_EMBEDDED_PLAYER", {"clientName":"WEB_EMBEDDED_PLAYER","clientVersion":"1.20240724.00.00","hl":"en","gl":"US"}),
    # --- candidates from yt-dlp practice ---
    C("IOS_19", {"clientName":"IOS","clientVersion":"19.29.1","deviceMake":"Apple","deviceModel":"iPhone16,2","osName":"iPhone","osVersion":"17.5.1.21F90","hl":"en","gl":"US"}, "com.google.ios.youtube/19.29.1 (iPhone16,2; U; CPU iOS 17_5_1 like Mac OS X)"),
    C("ANDROID_TESTSUITE", {"clientName":"ANDROID_TESTSUITE","clientVersion":"1.9","androidSdkVersion":30,"osName":"Android","osVersion":"11","hl":"en","gl":"US"}, "com.google.android.youtube/1.9 (Linux; U; Android 11) gzip"),
    C("MWEB", {"clientName":"MWEB","clientVersion":"2.20241202.07.00","hl":"en","gl":"US"}, "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1"),
    C("WEB_SAFARI", {"clientName":"WEB","clientVersion":"2.20241126.01.00","hl":"en","gl":"US"}, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/15.5 Safari/605.1.15"),
    C("TVHTML5_SIMPLY_EMBEDDED_PLAYER", {"clientName":"TVHTML5_SIMPLY_EMBEDDED_PLAYER","clientVersion":"2.0","hl":"en","gl":"US"}),
    C("WEB_CREATOR", {"clientName":"WEB_CREATOR","clientVersion":"1.20240710.00.00","hl":"en","gl":"US"}),
    C("VISIONOS", {"clientName":"VISIONOS","clientVersion":"1.02","deviceMake":"Apple","deviceModel":"Apple Vision Pro","osName":"visionOS","osVersion":"1.2.24","hl":"en","gl":"US"}, "Mozilla/5.0 (Apple Vision Pro; visionOS 1.2) AppleWebKit/605.1.15"),
]

DEFAULT_IDS = ["suoo5_h3KWU","sF80I-TQiW0","JD-kMIpDfnY","4t4AQ15yj1M","UJs6__K7gSY",
 "STeUOTUC0-k","xORCbIptqcc","YqGqy6agS08","4ignk2tBSgA","IAR3-WOBfwM","M8DpRFpmN8Q",
 "PJvVqqg1y_s","S0Am1Nlk_OA","UZPECBCa_bs","Zz8xAizBdDI",
 "fWWRzCIwm98","4xDzrJKXOOY","jNQXAC9IVRw","dQw4w9WgXcQ"]

def probe(args):
    vid, c = args
    body = {"context":{"client":c["client"]},"videoId":vid,
            "playbackContext":{"contentPlaybackContext":{"vis":0,"splay":False,"signatureTimestamp":20000}},
            "racyCheckOk":True,"contentCheckOk":True}
    req = urllib.request.Request(
        f"https://www.youtube.com/youtubei/v1/player?key={KEY}&prettyPrint=false",
        data=json.dumps(body).encode(), headers={"Content-Type":"application/json","User-Agent":c["ua"]})
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            d = json.loads(r.read())
    except Exception as e:
        return {"video":vid,"client":c["name"],"status":"HTTP_ERROR","reason":str(e)[:120],"muxed":0,"adaptive":0}
    ps = d.get("playabilityStatus",{})
    sd = d.get("streamingData",{})
    fmts = [f for f in sd.get("formats",[]) if f.get("url")]
    adap = [f for f in sd.get("adaptiveFormats",[]) if f.get("url")]
    return {"video":vid,"client":c["name"],"status":ps.get("status","?"),"reason":(ps.get("reason") or "")[:120],
            "muxed":len(fmts),"muxed_itags":[f.get("itag") for f in fmts],"adaptive":len(adap),
            "hls": bool(sd.get("hlsManifestUrl"))}

def main():
    ids = sys.argv[1:] or DEFAULT_IDS
    jobs = [(v,c) for v in ids for c in CLIENTS]
    results = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as ex:
        for res in ex.map(probe, jobs):
            results.append(res)
            print(json.dumps(res), flush=True)
    # summary
    print("\n=== per-video: any client OK with muxed? ===", file=sys.stderr)
    ok_mux = ok_any = 0
    for v in ids:
        rs = [r for r in results if r["video"]==v]
        good = [r["client"] for r in rs if r["status"]=="OK" and r["muxed"]>0]
        good_any = [r["client"] for r in rs if r["status"]=="OK" and (r["muxed"]>0 or r["adaptive"]>0 or r["hls"])]
        if good: ok_mux += 1
        if good_any: ok_any += 1
        print(f"{v}: muxed={good or '-'} any={good_any or '-'} statuses={ {r['client']:r['status'] for r in rs if r['status']!='OK'} }", file=sys.stderr)
    print(f"TOTAL {len(ids)} videos: OK+muxed {ok_mux}, OK+any-format {ok_any}", file=sys.stderr)
    print("=== per-client wins (OK+muxed) ===", file=sys.stderr)
    for c in CLIENTS:
        wins = sum(1 for r in results if r["client"]==c["name"] and r["status"]=="OK" and r["muxed"]>0)
        wins_any = sum(1 for r in results if r["client"]==c["name"] and r["status"]=="OK" and (r["muxed"]>0 or r["adaptive"]>0 or r["hls"]))
        print(f"{c['name']}: muxed {wins}, any {wins_any}", file=sys.stderr)

if __name__ == "__main__":
    main()
