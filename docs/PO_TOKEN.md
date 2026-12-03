# PO Token provider (bgutil, script mode) — install + proof notes

Acreetionious's tier-2 (yt-dlp) can load the **bgutil PO Token
provider** (Brainicism/bgutil-ytdlp-pot-provider) in **script mode**:
no persistent server; when a YouTube client flow requests a PO
token, yt-dlp spawns the provider's `generate_once.ts` under Deno,
on demand, and the script caches tokens on disk (default TTL 6h).
Deno's presence additionally enables yt-dlp's own built-in
JS-challenge solver (`jsc:deno`), which some clients need for
signature/nsig challenges — in the proof runs below, that solver
was part of the winning configuration.

## Configuration (all optional)

| Env | Meaning |
|---|---|
| `YTDLP_PLUGIN_DIR` | Dir holding `bgutil-ytdlp-pot-provider.zip`; passed via `--plugin-dirs` |
| `POT_SCRIPT_PATH` | The provider's `server` directory; passed as `youtubepot-bgutilscript:server_home=…` |
| `DENO_PATH` | Explicit deno binary; passed via `--js-runtimes deno:<path>` so the provider and the jsc solver find it under systemd's minimal PATH |
| `YTDLP_PATH` | yt-dlp binary (as before) |

PO is enabled only when `YTDLP_PLUGIN_DIR` **and** `POT_SCRIPT_PATH`
are both set. When it isn't, the service logs once that the PO
provider is unavailable and the yt-dlp tier behaves exactly as
before. With PO configured, the web attempt and a dedicated
`web-pot` attempt (`web_safari,mweb,web`) get a 120s budget (a cold
script generation can be slow; the provider plugin itself caps a
single script spawn at 20s).

## Install (pinned, tested 2026-12-02)

Run `tools/install-pot.sh` (as root on the target host), or by hand:

- **Deno v2.9.8** (plugin requires ≥ 2.4.3), official release
  `deno-x86_64-unknown-linux-gnu.zip`,
  sha256 `e890975bc2549807bbcc0b584ffafda72cc7c93349dd99c80483dd784f6c4609`
  (verified against the release's own `.sha256sum`).
- **bgutil-ytdlp-pot-provider 2.0.2** (latest release at test time;
  git HEAD `26475e9d3665b972c4aeb83b4dbaafcf64b88438`):
  `git clone --single-branch --branch 2.0.2 …`, then in `server/`:
  `deno install --allow-scripts=npm:canvas --frozen`
  (retry on cut connections — deno caches per-package progress).
- **Plugin**: release asset `bgutil-ytdlp-pot-provider.zip`,
  sha256 `a26b980bf6d8e8400d8f21445daa4d8381bf6183d20f0be309391f86b31e27ef`,
  placed unextracted in the plugin dir.
- **yt-dlp ≥ 2025.05.22** is a provider requirement; the build/test
  host used the repo's `tools/yt-dlp` standalone, version 2026.11.23.

Then uncomment the `YTDLP_PLUGIN_DIR` / `POT_SCRIPT_PATH` /
`DENO_PATH` lines in `acreetionious.service`, `daemon-reload`,
restart. The unit already sets `DENO_DIR` and `XDG_CACHE_HOME`
inside the service CacheDirectory so the home-less service user
can write deno's and bgutil's caches.

**Not committed to this repo:** the Deno binary, the provider
checkout, and its `node_modules` (the provider is GPL-3.0; both are
host runtime dependencies like yt-dlp). The local test install
lives in `tools/pot/` and is gitignored.

## Proof results — VM egress path, 2026-12-02 (bot-walled IP)

This VM's egress IP is bot-walled by YouTube, like usiso's — a
deliberately hard testbed. yt-dlp 2026.11.23 throughout.

**Baseline (plain yt-dlp, no plugin, no deno on PATH):**

- `jNQXAC9IVRw`: `ERROR: [youtube] jNQXAC9IVRw: Sign in to confirm you’re not a bot. Use --cookies-from-browser or --cookies for the authentication.`
- `fWWRzCIwm98`: same bot error, verbatim class.
- `dQw4w9WgXcQ` (control): OK.

**With the PO stack installed (plugin + server_home + Deno):**

- One full pass extracted **3/3**: `jNQXAC9IVRw` ("Me at the zoo",
  muxed itag 18), `fWWRzCIwm98` ("Light at the end of the tunnel",
  muxed itag 18, 42 formats), `dQw4w9WgXcQ` OK. Through the
  integrated service binary afterwards, `jNQXAC9IVRw` resolved via
  `ytdlp:default` (muxed=1, adaptive=24) in 14.6s.
- A repeat pass minutes later extracted **1/3** (only the control):
  both gated videos were back to the same bot `ERROR:` above.
- A third pass, via the repeatable `tools/pot_harness.py`
  (plain vs po-stack, same set): **plain 1/3, po-stack 2/3**
  (`jNQXAC9IVRw` extracted in po-stack mode; `fWWRzCIwm98` still
  walled that pass). Net across passes: the stack never did worse
  than plain and sometimes did strictly better, but no pass —
  plain or stacked — was stable for the walled videos.

**Attribution, honestly:** in the winning runs, *no* bgutil
`Generating a … PO Token` line appears. The wins came through
yt-dlp's default `tv_samsung`/`visionos` clients plus its built-in
**deno JS-challenge solver**. bgutil token generation *did* trigger
exactly once (a `web_safari` GVS request) and died at the plugin's
hardcoded 20s script timeout on this host's cutting proxy — while
the same `generate_once.ts`, run standalone, **did produce a valid
PO token** (37s wall, ~2s CPU; the time is network retries).
The script's token cache (6h TTL) means a production host pays
that cold cost rarely, and usiso's direct connection is far less
lossy than this VM's proxy.

**The limit, in the provider's own words** (bgutil README,
"Verification"): *"Also note that a PO Token does not bypass
IP-based login restrictions. If you still get "Sign in to confirm
you're not a bot" after a token was generated (common on
datacenter IPs), you additionally need to pass cookies."*
That matches the measurements: on a walled IP, every client's
*player* response is `LOGIN_REQUIRED` before any PO step is
reached, and success fluctuates per client/video/minute with the
IP's reputation. PO removes the *token* gate (GVS/player contexts,
403-prone format URLs); it does not, by itself, remove an
*IP-level* login wall. The remaining options for a walled host
are cookies from a real account or a clean exit IP — a deployment
decision, not a code gap this integration leaves open.
