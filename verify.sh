#!/bin/sh
# Source gate. Set RACE=1 for the Go race detector (needs a C toolchain).
set -eu
cd "$(dirname "$0")"
test -z "$(gofmt -l ./*.go)" || { echo "Run gofmt on the Go sources" >&2; exit 1; }
go mod verify
go vet -buildvcs=false ./...
go test -buildvcs=false -count=1 -v ./...
if [ "${RACE:-0}" = 1 ]; then
  CGO_ENABLED=1 go test -buildvcs=false -race -count=1 ./...
fi
if command -v node >/dev/null 2>&1; then node --check web/app.js; fi
d=$(mktemp -d)
trap 'rm -rf -- "$d"' EXIT INT TERM HUP
CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags='-s -w' -o "$d/slak" .
"$d/slak" -h >/dev/null
echo "Source checks passed. Verify browser and client separately; see DECISIONS.md."
