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
MCP_PID=""
TP_PID=""
start_mcp() {
  "$BASE/bin/agentos-mcp-armops" -addr 127.0.0.1:18086 >>"$LOG/mcp.log" 2>&1 &
  MCP_PID=$!
}
start_tp() {
  "$BASE/bin/touchpointd" -config /etc/agentos/touchpoint.json >>"$LOG/touchpointd.log" 2>&1 &
  TP_PID=$!
}
start_mcp
sleep 1
start_tp
echo $$ > "$DATA/run/anchor-supervisor.pid"
while [ "$stop" = "0" ]; do
  sleep 5
  if ! kill -0 "$MCP_PID" 2>/dev/null; then
    if [ "$stop" = "0" ]; then start_mcp; fi
  fi
  if ! kill -0 "$TP_PID" 2>/dev/null; then
    if [ "$stop" = "0" ]; then start_tp; fi
  fi
done
kill "$MCP_PID" "$TP_PID" 2>/dev/null
wait
