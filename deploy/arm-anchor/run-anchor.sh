#!/bin/sh
BASE=/opt/agentos
DATA=/var/lib/agentos
LOG="$DATA/logs"
mkdir -p "$LOG" "$DATA/run"
export GOMAXPROCS=1
export GOMEMLIMIT=64MiB
export AGENTOS_OBSERVABILITY_LOG_FILE="$DATA/observability.log.jsonl"
stop=0
trap 'stop=1' TERM INT
TP_PID=""
start_tp() {
  "$BASE/bin/touchpointd" -config /etc/agentos/touchpoint.json >>"$LOG/touchpointd.log" 2>&1 &
  TP_PID=$!
}
start_tp
echo $$ > "$DATA/run/anchor-supervisor.pid"
while [ "$stop" = "0" ]; do
  sleep 5
  if ! kill -0 "$TP_PID" 2>/dev/null; then
    if [ "$stop" = "0" ]; then start_tp; fi
  fi
done
kill "$TP_PID" 2>/dev/null
wait
