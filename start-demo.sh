#!/bin/sh
set -eu
umask 077
cd "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
STATE=${INBOX_DEMO_STATE:-${XDG_STATE_HOME:-$HOME/.local/state}/agent-inbox-demo}
LISTEN=${INBOX_DEMO_LISTEN:-127.0.0.1:8787}
case "$LISTEN" in
  127.0.0.1:*) ;;
  *) echo 'Use IPv4 loopback only.' >&2; exit 2 ;;
esac
case "${1:-}" in
  --init) mkdir -p "$STATE"; set -- -init ;;
  '') if [ ! -f "$STATE/inbox.db" ] || [ ! -f "$STATE/inbox.db.owner" ]; then
        echo 'Workspace not found. Check the storage location. For a NEW workspace only: sh ./start-demo.sh --init' >&2; exit 2
      fi; set -- ;;
  *) echo 'Usage: sh ./start-demo.sh [--init]' >&2; exit 2 ;;
esac
# Source checkouts always consult the Go build cache, including embedded web assets.
# A binary-only package can still start without a compiler.
if [ -f go.mod ]; then
    if ! command -v go >/dev/null 2>&1 || ! go version | grep -q '^go version go'; then
        echo 'Install Go 1.26 or later to start this source checkout.' >&2
        exit 2
    fi
    go build -trimpath -buildvcs=false -o inbox .
elif [ ! -x ./inbox ]; then
    echo 'No executable inbox binary or Go source checkout found.' >&2
    exit 2
fi
exec ./inbox -db "$STATE/inbox.db" -listen "$LISTEN" "$@"
