#!/usr/bin/env bash
# Tests the app on the connected phone or emulator against a real server with made-up videos.
# Needs Go, FFmpeg and the web app already built (see docs/ARCHITECTURE.md).
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'kill ${pid:-} 2>/dev/null || true; rm -rf "$work"' EXIT
mkdir "$work/media"
video=(-f lavfi -i "testsrc=s=640x360:r=24:d=600" -f lavfi -i "sine=d=600")
ffmpeg -v error "${video[@]}" -c:v libx264 -preset ultrafast -g 48 -pix_fmt yuv420p -c:a aac "$work/media/Direct (2020).mkv"
# A phone cannot play FFV1, so the server has to convert this one.
ffmpeg -v error "${video[@]}" -c:v ffv1 -pix_fmt yuv420p -c:a ac3 "$work/media/Convert (2021).mkv"
printf '1\n00:00:01,000 --> 00:09:59,000\nA subtitle\n' | tee "$work/media/Direct (2020).en.default.srt" >"$work/media/Convert (2021).en.default.srt"

(cd .. && go build -o "$work/videoplus" ./cmd/videoplus)
"$work/videoplus" --data "$work/data" --addr :8990 2>"$work/log" &
pid=$!
api() { curl -fsS -H "Authorization: Bearer ${token:-}" "http://127.0.0.1:8990$1" "${@:2}"; }
for _ in {1..50}; do curl -fs http://127.0.0.1:8990/api/status >/dev/null && break; sleep 0.2; done
token=$(api /api/setup -d '{"name":"matt","password":"test-password"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
api /api/libraries -d "{\"name\":\"Movies\",\"kind\":\"movies\",\"folders\":[{\"path\":\"$work/media\"}]}" >/dev/null
for _ in {1..100}; do api /api/items | grep -q '"total":2' && break; sleep 0.3; done
api /api/items | grep -q '"total":2' || { cat "$work/log"; exit 1; }

./gradlew :e2e:connectedReleaseAndroidTest "$@" || { tail -20 "$work/log"; exit 1; }
