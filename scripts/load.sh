#!/usr/bin/env bash
# Starts fleetd with the embedded broker, attaches N simulated robots, gives
# every robot a mission, and reports what the server measured.
#
#   scripts/load.sh [robots] [telemetry-interval] [seconds]
set -euo pipefail

ROBOTS="${1:-100}"
INTERVAL="${2:-100ms}"
SECONDS_TO_RUN="${3:-20}"

export FLEET_JWT_SECRET="load-test-secret-0123456789abcdef"
export FLEET_USERS="ops:ops-pw:operator"
export FLEET_HTTP_ADDR="127.0.0.1:${FLEET_LOAD_PORT_BASE:-47}080"
export FLEET_GRPC_ADDR="127.0.0.1:${FLEET_LOAD_PORT_BASE:-47}090"
export FLEET_EMBEDDED_BROKER="127.0.0.1:${FLEET_LOAD_PORT_BASE:-47}883"
BASE="http://$FLEET_HTTP_ADDR"

cd "$(dirname "$0")/.."
go build -o bin/fleetd ./cmd/fleetd
go build -o bin/robotsim ./cmd/robotsim

LOG="$(mktemp -d)"
bin/fleetd >"$LOG/fleetd.log" 2>&1 &
FLEETD=$!
trap 'kill $FLEETD ${SIM:-} 2>/dev/null || true; wait 2>/dev/null || true' EXIT

until curl -sf "$BASE/healthz" >/dev/null; do
  kill -0 $FLEETD 2>/dev/null || { echo "fleetd exited:"; tail -3 "$LOG/fleetd.log"; exit 1; }
  sleep 0.1
done

bin/robotsim -n "$ROBOTS" -interval "$INTERVAL" -speed 5 \
  -broker "tcp://$FLEET_EMBEDDED_BROKER" -grpc "$FLEET_GRPC_ADDR" >"$LOG/robotsim.log" 2>&1 &
SIM=$!

TOKEN=$(curl -sf "$BASE/v1/auth/token" -d '{"username":"ops","password":"ops-pw"}' | jq -r .token)
AUTH="Authorization: Bearer $TOKEN"

echo "waiting for $ROBOTS robots to be online and linked..."
for _ in $(seq 100); do
  READY=$(curl -sf -H "$AUTH" "$BASE/v1/robots" | jq '[.robots[] | select(.online and .linked)] | length')
  [ "$READY" = "$ROBOTS" ] && break
  sleep 0.2
done
echo "ready: $READY / $ROBOTS"

metric() { curl -sf "$BASE/metrics" | awk -v m="$1" '$1 ~ "^"m {s += $2} END {printf "%d", s}'; }

START_COUNT=$(metric fleet_telemetry_received_total)
START_TIME=$(date +%s)

curl -sf -H "$AUTH" "$BASE/v1/robots" | jq -r '.robots[].id' >"$LOG/robots.txt"
: >"$LOG/missions.txt"
while read -r id; do
  body=$(jq -nc --arg id "$id" '{robot_id: $id, target: {x: 25, y: 25}}')
  curl -sf -H "$AUTH" "$BASE/v1/missions" -d "$body" | jq -r .id >>"$LOG/missions.txt"
done <"$LOG/robots.txt"
CREATED=$(wc -l <"$LOG/missions.txt" | tr -d ' ')
echo "created $CREATED missions"

sleep "$SECONDS_TO_RUN"

ELAPSED=$(( $(date +%s) - START_TIME ))
RECEIVED=$(( $(metric fleet_telemetry_received_total) - START_COUNT ))
COMPLETED=0
while read -r m; do
  status=$(curl -sf -H "$AUTH" "$BASE/v1/missions/$m" | jq -r .mission.status)
  [ "$status" = "COMPLETED" ] && COMPLETED=$((COMPLETED + 1))
done <"$LOG/missions.txt"

echo
echo "robots                 $ROBOTS (telemetry every $INTERVAL)"
echo "window                 ${ELAPSED}s"
echo "telemetry stored       $RECEIVED ($(( RECEIVED / ELAPSED ))/s)"
echo "telemetry rejected     $(metric fleet_telemetry_rejected_total)"
echo "missions completed     $COMPLETED / $CREATED"
echo "linked robots          $(metric fleet_linked_robots)"
echo "fleetd RSS             $(( $(ps -o rss= -p $FLEETD) / 1024 )) MB"
echo "fleetd errors logged   $(grep -c '"level":"ERROR"' "$LOG/fleetd.log" || true)"
echo "logs                   $LOG"
