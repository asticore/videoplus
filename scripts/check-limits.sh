#!/usr/bin/env bash
# Fails when the program is too big, slow to start or uses too much memory (F-02).
set -euo pipefail
bin=${1:?usage: check-limits.sh path/to/videoplus}
max_mb=60 max_start_ms=3000 max_rss_mb=100

size=$(($(stat -c %s "$bin") / 1000000))
data=$(mktemp -d)
start=$(date +%s%3N)
"$bin" --data "$data" --addr 127.0.0.1:18990 2>"$data/log" &
pid=$!
trap 'kill $pid 2>/dev/null || true; wait $pid 2>/dev/null || true; rm -rf "$data"' EXIT
until curl -fs http://127.0.0.1:18990/api/status >/dev/null; do
  if ! kill -0 $pid 2>/dev/null || (($(date +%s%3N) - start > 20000)); then cat "$data/log"; exit 1; fi
  sleep 0.05
done
took=$(($(date +%s%3N) - start))
sleep 5
rss=$(($(awk '/^VmRSS/ {print $2}' /proc/$pid/status) / 1000))

echo "size ${size} MB (limit $max_mb), start ${took} ms (limit $max_start_ms), idle memory ${rss} MB (limit $max_rss_mb)"
((size <= max_mb && took <= max_start_ms && rss <= max_rss_mb))
