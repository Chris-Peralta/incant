#!/usr/bin/env bash
# Downloads and unpacks pinned models and datasets into testdata/external.
# Usage: fetch.sh [group...]   groups: models dictation tts devclean datasets alignments licenses (default: all), candidates (models only for comparison, only on request)
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
ext="$here/../../testdata/external"
groups=("${@:-models dictation tts devclean datasets alignments licenses}")
# macOS has shasum, not sha256sum.
if command -v sha256sum >/dev/null; then sha256() { sha256sum "$@"; }; else sha256() { shasum -a 256 "$@"; }; fi
want() { [[ " ${groups[*]} " == *" $1 "* ]]; }

fetch() {
  local dir=$1 file=$2 sum=$3 url=$4
  mkdir -p "$dir"
  if [ ! -f "$dir/$file" ] || ! echo "$sum  $dir/$file" | sha256 -c --quiet - 2>/dev/null; then
    echo "fetching $file"
    curl -sSfL --retry 5 --retry-delay 5 --retry-all-errors -o "$dir/$file.part" "$url"
    echo "$sum  $dir/$file.part" | sha256 -c --quiet -
    mv "$dir/$file.part" "$dir/$file"
  fi
  local stamp="$dir/.$file.unpacked"
  [ -f "$stamp" ] && return
  case $file in
    speech_commands*) mkdir -p "$dir/speech_commands" && tar xzf "$dir/$file" -C "$dir/speech_commands" ;;
    *.tar.bz2) tar xjf "$dir/$file" -C "$dir" ;;
    *.tar.gz) tar xzf "$dir/$file" -C "$dir" ;;
    *.zip) unzip -q -o "$dir/$file" -d "$dir" ;;
  esac
  touch "$stamp"
}

while read -r group file sum url; do
  [[ -z $group || $group == \#* ]] && continue
  want "$group" || continue
  case $group in tts|dictation|candidates) dir="$ext/models" ;; devclean) dir="$ext/datasets" ;; *) dir="$ext/$group" ;; esac
  fetch "$dir" "$file" "$sum" "$url"
done < "$here/manifest.txt"

# Word alignments for LibriSpeech (Montreal Forced Aligner output, mirrored
# from CorentinJ/librispeech-alignments), pinned to a dataset revision.
if want alignments; then
  rev=89e76f7abc5f43123505452b253a995713377be0
  base="https://huggingface.co/datasets/Holger1997/LibriSpeech-Alignments/resolve/$rev"
  out="$ext/datasets/alignments"
  mkdir -p "$out"
  if [ ! -f "$out/.done" ]; then
    curl -sSfL "https://huggingface.co/api/datasets/Holger1997/LibriSpeech-Alignments/revision/$rev" \
      | jq -r '.siblings[].rfilename' | grep -E '^LibriSpeech/(dev-clean|test-clean|train-clean-100)/.*alignment.txt$' \
      | xargs -P 16 -I{} sh -c 'mkdir -p "$(dirname "$1/$2")" && curl -sSfL -o "$1/$2" "$0/$2"' "$base" "$out" {}
    touch "$out/.done"
  fi
fi
