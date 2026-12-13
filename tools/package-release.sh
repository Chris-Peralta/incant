#!/usr/bin/env bash
# Packs dist/ for a GitHub release, into $OUT (default out/):
#   incant-<os>-<arch>.tar.gz  incant and its libraries; on macOS
#                                      Incant.app, which holds both
# It unpacks into incant/. The models are not in it: incant model add
# downloads them, each checked against its release's checksum.txt.
set -euo pipefail
cd "$(dirname "$0")/.."
os=$(uname -s | tr A-Z a-z) arch=$(uname -m)
[ "$arch" = aarch64 ] && arch=arm64
out=${OUT:-out}
stage=$out/.stage
rm -rf "$stage"
trap 'rm -rf "$stage"' EXIT
h=$stage/incant
mkdir -p "$h"
if [ "$os" = darwin ]; then
  cp -R dist/Incant.app "$h/"
else
  cp dist/incant dist/lib* "$h/"
fi
cp LICENSE LICENSE-APACHE tools/release/THIRD_PARTY_NOTICES.md "$h/"
cp -R testdata/external/licenses "$h/licenses"
rm -f "$h"/licenses/.*.unpacked
tar czf "$out/incant-$os-$arch.tar.gz" -C "$stage" incant
ls -l "$out"
