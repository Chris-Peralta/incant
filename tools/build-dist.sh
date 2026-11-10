#!/usr/bin/env bash
# Builds dist/voiced with its shared libraries beside it, found through an
# rpath relative to the binary ($ORIGIN on Linux, @executable_path on macOS).
set -euo pipefail
cd "$(dirname "$0")/.."
mod="$(cd helper && go env GOMODCACHE)/github.com/k2-fsa"
case "$(uname -s)/$(uname -m)" in
  Linux/x86_64) lib=$mod/sherpa-onnx-go-linux@v1.13.8/lib/x86_64-unknown-linux-gnu rpath='$ORIGIN' ext=so ;;
  Linux/aarch64) lib=$mod/sherpa-onnx-go-linux@v1.13.8/lib/aarch64-unknown-linux-gnu rpath='$ORIGIN' ext=so ;;
  Darwin/arm64) lib=$mod/sherpa-onnx-go-macos@v1.13.8/lib/aarch64-apple-darwin rpath=@executable_path ext=dylib ;;
  Darwin/x86_64) lib=$mod/sherpa-onnx-go-macos@v1.13.8/lib/x86_64-apple-darwin rpath=@executable_path ext=dylib ;;
  *) echo "unsupported platform: $(uname -s)/$(uname -m)" >&2; exit 1 ;;
esac
mkdir -p dist
(cd helper && CGO_LDFLAGS="-Wl,-rpath,$rpath" go build -o ../dist/voiced ./cmd/voiced)
# The macOS libraries name each other as @rpath/... and carry @loader_path,
# so copying them beside the binary is enough.
install -m 0644 "$lib/libsherpa-onnx-c-api.$ext" "$lib/libonnxruntime.$ext" dist/
# Development convenience: the helper looks for models/ next to itself.
[ -e dist/models ] || ln -s ../testdata/external/models dist/models
