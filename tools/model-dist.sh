#!/usr/bin/env bash
# Checks incant model on dist/, in a directory with no models beside it:
# list with nothing installed, add from a mirror, list again.
set -euo pipefail
cd "$(dirname "$0")/.."
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
if [ -d dist/Incant.app ]; then
  cp -R dist/Incant.app "$dir/"
  incant=$dir/Incant.app/Contents/MacOS/incant
else
  mkdir "$dir/bin"
  cp dist/incant dist/lib* "$dir/bin/"
  incant=$dir/bin/incant
fi
export INCANT_CONFIG_DIR=$dir/config INCANT_DATA_DIR=$dir/data INCANT_CACHE_DIR=$dir/cache
mirror=$dir/mirror
mkdir "$mirror"
cp testdata/external/models/silero_vad.onnx "$mirror/"
sum=$( (sha256sum "$mirror/silero_vad.onnx" 2>/dev/null || shasum -a 256 "$mirror/silero_vad.onnx") | cut -d' ' -f1)
printf 'silero_vad.onnx\t%s\n' "$sum" >"$mirror/checksum.txt"

grep -q "incant model add" <<<"$("$incant" model list)" || { echo "FAIL: list with nothing installed"; exit 1; }
"$incant" model add -yes -mirror "$mirror" silero_vad.onnx
[ -f "$INCANT_DATA_DIR/models/silero_vad.onnx" ] || { echo "FAIL: add installed nothing"; exit 1; }
grep -q "silero_vad.onnx *vad" <<<"$("$incant" model list)" || { echo "FAIL: list does not show the VAD"; exit 1; }
echo "incant model works on $(uname -s)/$(uname -m)"
