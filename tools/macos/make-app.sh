#!/usr/bin/env bash
# Usage: make-app.sh INCANT LIBDIR APP
# Makes APP, Incant.app, from the binary INCANT and the libraries in
# LIBDIR, signed ad hoc: the executable macOS charges the microphone to.
set -euo pipefail
incant=$1 libs=$2 app=$3
version=$("$incant" version | awk '{print $2}' | tr -d ,)
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Frameworks"
sed "s/VERSION/$version/g" "$(dirname "$0")/Info.plist" > "$app/Contents/Info.plist"
install -m 0755 "$incant" "$app/Contents/MacOS/incant"
install -m 0644 "$libs/libsherpa-onnx-c-api.dylib" "$libs/libonnxruntime.dylib" "$app/Contents/Frameworks/"
codesign --force --sign - "$app/Contents/Frameworks/"*.dylib
codesign --force --sign - "$app"
codesign --verify --strict "$app"
