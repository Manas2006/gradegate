#!/usr/bin/env bash
# Starts the fake internet and the gateway, opens the dashboard, replays one
# deadline, and leaves everything running until Ctrl-C so you can poke at it.
#
#   ./scripts/demo.sh                                   # dynamic allocation, direct Maven
#   ./scripts/demo.sh -strategy static -min-ports 16    # watch reservations run out
#   DEPS=mirror ./scripts/demo.sh -strategy pooled      # the configuration that holds up
#
# Extra arguments go to gradegate. DEPS, WINDOW and STUDENTS go to deadline.
set -euo pipefail
cd "$(dirname "$0")/.."
DEPS=${DEPS:-direct}
WINDOW=${WINDOW:-30s}
STUDENTS=${STUDENTS:-100}

go build -o bin/ ./cmd/...
./bin/fakenet >/tmp/gradegate-fakenet.log 2>&1 &
FAKENET=$!
./bin/gradegate "$@" &
GW=$!
trap 'kill $GW $FAKENET 2>/dev/null || true' EXIT
sleep 1

URL=http://127.0.0.1:8080/
if command -v open >/dev/null; then open "$URL"; elif command -v xdg-open >/dev/null; then xdg-open "$URL" >/dev/null 2>&1 || true; fi
echo "dashboard: $URL   (replaying the deadline in 3s)"
sleep 3
./bin/deadline -deps "$DEPS" -window "$WINDOW" -students "$STUDENTS"
echo
echo "gateway still running at $URL - Ctrl-C to stop. Try:"
echo "  curl -p -x http://s001-1:project-weather@127.0.0.1:8080 'http://api.open-meteo.com:443/v1/forecast?latitude=30.27&longitude=-97.74'"
echo "  curl -p -x http://s002-1:a3-minispotify@127.0.0.1:8080 http://api.open-meteo.com:443/   # blocked: not on A3's allowlist"
wait $GW
