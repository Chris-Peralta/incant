#!/usr/bin/env bash
# Checks dist/Incant.app on a Mac: it is signed and well formed, a relay
# starts it through Launch Services as the daemon, with its own
# libraries, and an incant outside the app starts no daemon. It cannot
# check the microphone permission, which needs a person to grant it.
set -euo pipefail
cd "$(dirname "$0")/../.."
dir=$(mktemp -d)
# The daemon writes its pid, so it is stopped however the check ends.
trap 'f=$dir/run/incant/incant.pid; [ -s "$f" ] && { kill "$(cat "$f")" 2>/dev/null || true; }; rm -rf "$dir"' EXIT
cp -R dist/Incant.app "$dir/"
ln -s "$PWD/testdata/external/models" "$dir/models"
export TMPDIR=$dir/run INCANT_CONFIG_DIR=$dir/config INCANT_CACHE_DIR=$dir/cache INCANT_DATA_DIR=$dir/data
mkdir -m 0700 "$TMPDIR"
app=$dir/Incant.app exe=$dir/Incant.app/Contents/MacOS/incant
codesign --verify --strict "$app"
plutil -lint "$app/Contents/Info.plist"
[ "$(plutil -extract NSMicrophoneUsageDescription raw "$app/Contents/Info.plist")" != "" ]

"$exe" model add sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000   # installed: this chooses it
sock=$("$exe" endpoint)
[ -S "$sock" ] || { echo "no socket at $sock"; exit 1; }
pid=$("$exe" status -json | python3 -c 'import json, sys; print(json.load(sys.stdin)["pid"])')
# Launch Services started it, not the relay: its parent is launchd.
[ "$(ps -o ppid= -p "$pid" | tr -d ' ')" = 1 ] || { echo "the daemon's parent is not launchd"; ps -o ppid=,comm= -p "$pid"; exit 1; }
ps -o comm= -p "$pid" | grep -q 'Incant.app/Contents/MacOS/incant' || { echo "the daemon is not the app"; exit 1; }
grep -q "daemon pid $pid" "$INCANT_CACHE_DIR/daemon.log"

# An incant outside the app refuses to be a daemon's relay.
cp "$exe" "$app"/Contents/Frameworks/*.dylib "$dir/"
if out=$("$dir/incant" connect </dev/null 2>&1); then echo "a relay outside the app connected"; exit 1; fi
echo "$out" | grep -q "Incant.app" || { echo "unexpected: $out"; exit 1; }

kill "$pid"
for _ in $(seq 100); do kill -0 "$pid" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$pid" 2>/dev/null; then echo "the daemon did not exit"; exit 1; fi
[ ! -e "$sock" ]
echo "Incant.app works as the daemon"
