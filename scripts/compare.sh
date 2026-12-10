#!/usr/bin/env bash
# Replays the same 11:59 PM rush against seven gateway configurations and
# prints a comparison table. Every run uses the same seed, so the same
# students submit at the same moments; only the egress design changes.
#
#   WINDOW=30s STUDENTS=100 SEED=1 ./scripts/compare.sh
set -euo pipefail
cd "$(dirname "$0")/.."
WINDOW=${WINDOW:-30s}
STUDENTS=${STUDENTS:-100}
SEED=${SEED:-1}
ASSIGNMENT=${ASSIGNMENT:-project-weather}

go build -o bin/ ./cmd/...
mkdir -p results
GW=""
./bin/fakenet >/tmp/gradegate-fakenet.log 2>&1 &
FAKENET=$!
trap 'kill $FAKENET 2>/dev/null || true; [ -n "$GW" ] && kill $GW 2>/dev/null || true' EXIT
sleep 0.5

run() {
  local name=$1 deps=$2
  shift 2
  echo
  echo "=== $name: gradegate $* (deps via $deps)"
  ./bin/gradegate -quiet "$@" >"/tmp/gradegate-$name.log" 2>&1 &
  GW=$!
  sleep 0.7
  ./bin/deadline -assignment "$ASSIGNMENT" -deps "$deps" -window "$WINDOW" -students "$STUDENTS" \
    -seed "$SEED" -out "results/$name.json" | tail -9
  kill "$GW" 2>/dev/null || true
  wait "$GW" 2>/dev/null || true
  GW=""
}

run 1-static-4       direct -strategy static  -min-ports 4
run 2-static-16      direct -strategy static  -min-ports 16
run 3-dynamic-naive  direct -strategy dynamic -min-ports 4 -max-ports 64 -naive-blocks
run 4-dynamic        direct -strategy dynamic -min-ports 4 -max-ports 64
run 5-pooled         direct -strategy pooled  -max-ports 64
run 6-dynamic-mirror mirror -strategy dynamic -min-ports 4 -max-ports 64
run 7-pooled-mirror  mirror -strategy pooled  -max-ports 64

echo
./bin/deadline -report results/[1-7]-*.json | tee results/comparison.md
