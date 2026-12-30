#!/bin/sh
set -eu
umask 077
cd "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
STATE=${SLAK_DEMO_STATE:-${INBOX_DEMO_STATE:-}}
if [ -z "$STATE" ]; then
  STATE=${XDG_STATE_HOME:-$HOME/.local/state}/slak-demo
  OLD=${XDG_STATE_HOME:-$HOME/.local/state}/agent-inbox-demo
  if [ ! -f "$STATE/inbox.db" ] && [ -f "$OLD/inbox.db" ]; then
    STATE=$OLD
  fi
fi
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
if [ -f ./slak ]; then
    [ -x ./slak ] || chmod u+x ./slak
elif [ -f ./inbox ]; then
    [ -x ./inbox ] || chmod u+x ./inbox
    ln -sf inbox slak
else
    if ! command -v go >/dev/null 2>&1 || ! go version | grep -q '^go version go'; then
        echo 'Use a matching precompiled release or install Go from https://go.dev/dl/ first.' >&2
        exit 2
    fi
    go build -trimpath -buildvcs=false -o slak .
fi
exec ./slak -db "$STATE/inbox.db" -listen "$LISTEN" "$@"
