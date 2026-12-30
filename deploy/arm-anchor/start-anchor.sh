#!/bin/sh
DATA=/var/lib/agentos
PIDFILE="$DATA/run/anchor-supervisor.pid"
if [ -f "$PIDFILE" ]; then
  pid=$(cat "$PIDFILE" 2>/dev/null)
  if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
    exit 0
  fi
fi
setsid nohup /bin/sh /opt/agentos/bin/run-anchor.sh >/dev/null 2>&1 &
sleep 1
