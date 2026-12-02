#!/usr/bin/env python3
"""PO-token harness for Acreetionious (NOT shipped in the binary).

Measures the bot-walled reference set through yt-dlp in two modes:
  plain     — yt-dlp alone (no plugin, deno NOT on PATH)
  po-stack  — bgutil plugin + server_home + deno on PATH/DENO_DIR
For each video x mode: OK (extraction produced formats with URLs,
and whether a muxed format exists) or FAIL with the error class.

Usage: python3 tools/pot_harness.py [videoId ...]
Defaults: jNQXAC9IVRw, fWWRzCIwm98 (bot-walled), dQw4w9WgXcQ (control).
Paths default to this repo's tools/yt-dlp + tools/pot/ install and
can be overridden with YTDLP_PATH / POT_HOME env.

Results are path-dependent: a bot-walled egress IP will fluctuate
per client/video/minute. Record the date and path with any numbers.
"""
import json, os, subprocess, sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
YTDLP = os.environ.get("YTDLP_PATH", os.path.join(ROOT, "tools", "yt-dlp"))
POT_HOME = os.environ.get("POT_HOME", os.path.join(ROOT, "tools", "pot"))
DEFAULT_IDS = ["jNQXAC9IVRw", "fWWRzCIwm98", "dQw4w9WgXcQ"]


def classify(err):
    t = err.lower()
    if "not a bot" in t:
        return "login-required (YouTube bot check)"
    if "private" in t:
        return "private"
    if "sign in" in t or "login" in t or "cookies" in t:
        return "login-required"
    if "age" in t:
        return "age-gate"
    return "unavailable"


def run(vid, mode):
    env = dict(os.environ)
    args = [YTDLP, "-j", "--no-playlist", "--no-warnings"]
    if mode == "po-stack":
        env["PATH"] = os.path.join(POT_HOME, "deno") + os.pathsep + env.get("PATH", "")
        env["DENO_DIR"] = os.path.join(POT_HOME, "deno-cache")
        args += ["--plugin-dirs", os.path.join(POT_HOME, "plugins"),
                 "--extractor-args",
                 "youtubepot-bgutilscript:server_home=" +
                 os.path.join(POT_HOME, "bgutil-ytdlp-pot-provider", "server")]
    args.append(f"https://www.youtube.com/watch?v={vid}")
    try:
        p = subprocess.run(args, capture_output=True, text=True, timeout=240, env=env)
    except subprocess.TimeoutExpired:
        return {"video": vid, "mode": mode, "ok": False, "class": "timeout"}
    if p.returncode == 0 and p.stdout.strip():
        try:
            d = json.loads(p.stdout)
        except json.JSONDecodeError:
            return {"video": vid, "mode": mode, "ok": False, "class": "bad-json"}
        mux = [f for f in d.get("formats", [])
               if f.get("url") and f.get("vcodec") not in (None, "none")
               and f.get("acodec") not in (None, "none")]
        return {"video": vid, "mode": mode, "ok": True,
                "title": d.get("title", "")[:50], "muxed": len(mux),
                "formats": len(d.get("formats", []))}
    return {"video": vid, "mode": mode, "ok": False, "class": classify(p.stderr)}


def main():
    ids = sys.argv[1:] or DEFAULT_IDS
    for mode in ("plain", "po-stack"):
        ok = 0
        for vid in ids:
            r = run(vid, mode)
            print(json.dumps(r), flush=True)
            ok += bool(r["ok"])
        print(f"== {mode}: {ok}/{len(ids)} extracted", file=sys.stderr)


if __name__ == "__main__":
    main()
