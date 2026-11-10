#!/usr/bin/env bash
# Packs dist/ and the models it needs for a GitHub release, into $OUT
# (default out/):
#   voxmacs-helper-<os>-<arch>.tar.gz  helper, libraries, command model, VAD
#   voxmacs-dictation-model.tar.gz     optional Parakeet, with --dictation
# Both unpack into voxmacs-helper/, so the dictation model lands beside the
# others.
set -euo pipefail
cd "$(dirname "$0")/.."
models=testdata/external/models
ctc=sherpa-onnx-nemo-streaming-fast-conformer-ctc-en-480ms-int8
dict=sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8
os=$(uname -s | tr A-Z a-z) arch=$(uname -m)
[ "$arch" = aarch64 ] && arch=arm64
out=${OUT:-out}
# Staged beside the output, not in /tmp: the models are hundreds of MB.
stage=$out/.stage
rm -rf "$stage"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/voxmacs-helper/models/$ctc"

h=$stage/voxmacs-helper
cp dist/voiced dist/lib* "$h/"
cp "$models/$ctc/model.int8.onnx" "$models/$ctc/tokens.txt" "$h/models/$ctc/"
cp "$models/silero_vad.onnx" "$h/models/"
notices() { cp LICENSE tools/release/THIRD_PARTY_NOTICES.md "$1/" && cp -R testdata/external/licenses "$1/licenses" && rm -f "$1"/licenses/.*.unpacked; }
notices "$h"
tar czf "$out/voxmacs-helper-$os-$arch.tar.gz" -C "$stage" voxmacs-helper

if [ "${1:-}" = --dictation ]; then
  d=$stage/dictation/voxmacs-helper/models/$dict
  mkdir -p "$d"
  cp "$models/$dict"/{encoder,decoder,joiner}.int8.onnx "$models/$dict/tokens.txt" "$d/"
  notices "$stage/dictation/voxmacs-helper"
  tar czf "$out/voxmacs-dictation-model.tar.gz" -C "$stage/dictation" voxmacs-helper
fi
ls -l "$out"
