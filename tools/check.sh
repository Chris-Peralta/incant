#!/usr/bin/env bash
# Incant's own checks: go vet and the Go tests, on its fixture.
set -euo pipefail
cd "$(dirname "$0")/.."
go vet ./...
# Only the scorer knows what runs a CTC model, and it knows no grammar.
go list -f '{{.ImportPath}} {{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}} ' ./... | awk '
  { scorer = $1 ~ /\/internal\/scorer$/ }
  !scorer && / github.com\/yalue\/onnxruntime_go / { print $1 " imports onnxruntime_go, which only internal/scorer may"; bad = 1 }
  scorer && /\/incant\/(grammar|internal\/recognizer|internal\/tokens) / { print $1 " imports grammar, internal/recognizer or internal/tokens"; bad = 1 }
  END { exit bad }'
go test -count=1 ./...
