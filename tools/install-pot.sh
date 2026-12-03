#!/bin/sh
# install-pot.sh — install the bgutil PO Token provider stack for
# Acreetionious's yt-dlp tier (script mode, Deno, on-demand).
#
# Pinned versions (tested 2026-12-02, see docs/PO_TOKEN.md):
#   bgutil-ytdlp-pot-provider  2.0.2   (git tag; plugin zip below)
#   Deno                       v2.9.8  (x86_64 linux; plugin needs >= 2.4.3)
#   yt-dlp                     >= 2025.05.22 required by the provider
#                              (NOT installed by this script — install
#                              the official standalone binary separately,
#                              e.g. to /usr/local/bin/yt-dlp)
#
# Layout produced (defaults match acreetionious.service):
#   $POT_HOME/                 git clone of the provider (tag 2.0.2)
#   $POT_HOME/server/          provider script home (POT_SCRIPT_PATH)
#   $POT_HOME/plugins/         bgutil-ytdlp-pot-provider.zip (YTDLP_PLUGIN_DIR)
#   $DENO_DEST                 deno binary (DENO_PATH)
#
# Nothing here is vendored into the Acreetionious git repo: the
# provider is GPL-3.0 and Deno is a large binary; both are runtime
# dependencies installed on the host, like yt-dlp itself.
set -eu

POT_HOME="${POT_HOME:-/opt/bgutil-ytdlp-pot-provider}"
DENO_DEST="${DENO_DEST:-/usr/local/bin/deno}"
BGUTIL_VERSION="2.0.2"
BGUTIL_ZIP_SHA256="a26b980bf6d8e8400d8f21445daa4d8381bf6183d20f0be309391f86b31e27ef"
DENO_VERSION="v2.9.8"
DENO_ZIP_SHA256="e890975bc2549807bbcc0b584ffafda72cc7c93349dd99c80483dd784f6c4609"

case "$(uname -m)" in
  x86_64) ;;
  *) echo "this pinned script is x86_64-only (deno asset); adjust DENO_ZIP_SHA256 for your arch" >&2; exit 1 ;;
esac

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "== Deno $DENO_VERSION -> $DENO_DEST"
curl -fsSL -o "$tmp/deno.zip" "https://github.com/denoland/deno/releases/download/$DENO_VERSION/deno-x86_64-unknown-linux-gnu.zip"
echo "$DENO_ZIP_SHA256  $tmp/deno.zip" | sha256sum -c -
python3 -c "import zipfile,sys; zipfile.ZipFile('$tmp/deno.zip').extractall('$tmp/deno')"
install -m 0755 "$tmp/deno/deno" "$DENO_DEST"
"$DENO_DEST" --version | head -1

echo "== bgutil-ytdlp-pot-provider $BGUTIL_VERSION -> $POT_HOME"
if [ ! -d "$POT_HOME/.git" ]; then
  git clone --single-branch --branch "$BGUTIL_VERSION" --depth 1 \
    https://github.com/Brainicism/bgutil-ytdlp-pot-provider.git "$POT_HOME"
fi
mkdir -p "$POT_HOME/plugins"
curl -fsSL -o "$POT_HOME/plugins/bgutil-ytdlp-pot-provider.zip" \
  "https://github.com/Brainicism/bgutil-ytdlp-pot-provider/releases/download/$BGUTIL_VERSION/bgutil-ytdlp-pot-provider.zip"
echo "$BGUTIL_ZIP_SHA256  $POT_HOME/plugins/bgutil-ytdlp-pot-provider.zip" | sha256sum -c -

echo "== Provider dependencies (deno install, frozen lockfile)"
# The egress path on some hosts cuts long downloads; deno caches
# progress per package, so a couple of retries converge.
cd "$POT_HOME/server"
n=0
until [ "$n" -ge 5 ]; do
  if "$DENO_DEST" install --allow-scripts=npm:canvas --frozen; then break; fi
  n=$((n+1)); echo "deno install attempt $n failed, retrying..."
  [ "$n" -lt 5 ] || { echo "deno install failed after 5 attempts" >&2; exit 1; }
done

cat <<EOF

Done. Wire it into acreetionious.service (uncomment in the unit):
  Environment=YTDLP_PLUGIN_DIR=$POT_HOME/plugins
  Environment=POT_SCRIPT_PATH=$POT_HOME/server
  Environment=DENO_PATH=$DENO_DEST
Then: systemctl daemon-reload && systemctl restart acreetionious
Verify in the journal: "ytdlp PO provider: bgutil script mode enabled"
EOF
