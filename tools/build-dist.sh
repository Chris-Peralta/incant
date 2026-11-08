#!/usr/bin/env bash
# Builds dist/voiced with its shared libraries beside it, found via $ORIGIN.
set -euo pipefail
cd "$(dirname "$0")/.."
lib="$(cd helper && go env GOMODCACHE)/github.com/k2-fsa/sherpa-onnx-go-linux@v1.13.8/lib/x86_64-unknown-linux-gnu"
mkdir -p dist
(cd helper && CGO_LDFLAGS='-Wl,-rpath,$ORIGIN' go build -o ../dist/voiced ./cmd/voiced)
install -m 0644 "$lib/libsherpa-onnx-c-api.so" "$lib/libonnxruntime.so" dist/
# Development convenience: the helper looks for models/ next to itself.
[ -e dist/models ] || ln -s ../testdata/external/models dist/models
