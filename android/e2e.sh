#!/usr/bin/env bash
# Tests the app on the connected phone or emulator against a real server with made-up videos.
# Needs Go, FFmpeg and the web app already built (see docs/ARCHITECTURE.md).
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'kill ${pid:-} ${tv:-} 2>/dev/null || true; rm -rf "$work"' EXIT
mkdir "$work/media"
video=(-f lavfi -i "testsrc=s=640x360:r=24:d=600" -f lavfi -i "sine=d=600")
ffmpeg -v error "${video[@]}" -c:v libx264 -preset ultrafast -g 48 -pix_fmt yuv420p -c:a aac "$work/media/Direct (2020).mkv"
ffmpeg -v error -f lavfi -i "testsrc=s=640x480" -frames:v 1 "$work/e2e-photo.jpg"
# A phone cannot play FFV1, so the server has to convert this one.
ffmpeg -v error "${video[@]}" -c:v ffv1 -pix_fmt yuv420p -c:a ac3 "$work/media/Convert (2021).mkv"
printf '1\n00:00:01,000 --> 00:09:59,000\nA subtitle\n' | tee "$work/media/Direct (2020).en.default.srt" >"$work/media/Convert (2021).en.default.srt"

# A made-up TV provider, for live TV that the phone plays without the server.
mkdir "$work/tv"
ffmpeg -v error -f lavfi -i "testsrc=s=640x360:r=24:d=120" -f lavfi -i "sine=d=120" -c:v libx264 -preset ultrafast -g 48 -pix_fmt yuv420p -c:a aac -f hls -hls_time 2 -hls_list_size 0 "$work/tv/one.m3u8"
printf '#EXTM3U\n#EXTINF:-1 group-title="Test",Channel One\nhttp://10.0.2.2:8991/one.m3u8\n' >"$work/tv/list.m3u"
python3 -I -m http.server 8991 --bind 127.0.0.1 --directory "$work/tv" >/dev/null 2>&1 &
tv=$!

(cd .. && go build -o "$work/videoplus" ./cmd/videoplus)
"$work/videoplus" --data "$work/data" --addr :8990 2>"$work/log" &
pid=$!
api() { curl -fsS -H "Authorization: Bearer ${token:-}" "http://127.0.0.1:8990$1" "${@:2}"; }
for _ in {1..50}; do curl -fs http://127.0.0.1:8990/api/status >/dev/null && break; sleep 0.2; done
token=$(api /api/setup -d '{"name":"matt","email":"matt@example.com","password":"test-password"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
api /api/libraries -d "{\"name\":\"Movies\",\"kind\":\"movies\",\"folders\":[{\"path\":\"$work/media\"}]}" >/dev/null
for _ in {1..100}; do api /api/items | grep -q '"total":2' && break; sleep 0.3; done
api /api/items | grep -q '"total":2' || { cat "$work/log"; exit 1; }

./gradlew -q :app:assembleRelease :e2e:assembleRelease
adb=${ANDROID_HOME:?set ANDROID_HOME to the Android SDK}/platform-tools/adb
test=io.github.asticore.videoplus.e2e
shots=e2e/build/screenshots
"$adb" uninstall io.github.asticore.videoplus >/dev/null 2>&1 || true
"$adb" install -r app/build/outputs/apk/release/app-release.apk
"$adb" install -r e2e/build/outputs/apk/release/e2e-release.apk
"$adb" shell "svc power stayon true; input keyevent WAKEUP; wm dismiss-keyguard; settings put global hide_error_dialogs 1; settings put secure immersive_mode_confirmations confirmed"
# A photo for the backup to find. The permissions are what the app would ask for.
for p in READ_MEDIA_IMAGES READ_MEDIA_VIDEO ACCESS_MEDIA_LOCATION POST_NOTIFICATIONS; do "$adb" shell pm grant io.github.asticore.videoplus "android.permission.$p"; done
"$adb" shell "mkdir -p /sdcard/DCIM/Camera"
"$adb" push -q "$work/e2e-photo.jpg" /sdcard/DCIM/Camera/
"$adb" shell content call --uri content://media --method scan_file --arg /storage/emulated/0/DCIM/Camera/e2e-photo.jpg >/dev/null
"$adb" logcat -c
"$adb" shell "rm -rf /data/local/tmp/videoplus && mkdir /data/local/tmp/videoplus"
# Any arguments are passed on, such as -e wait 300 for a slow emulator.
"$adb" shell am instrument -w "$@" "$test/androidx.test.runner.AndroidJUnitRunner" | tee "$work/result"
rm -rf "$shots" && mkdir -p "$shots"
"$adb" pull -q /data/local/tmp/videoplus/. "$shots" || true
# The server must hold the photo that the phone then removed.
if grep -q '^OK (' "$work/result"; then
  [ -n "$(find "$work/data" -name 'e2e-photo*.jpg')" ] && exit
  echo "the backed up photo is not on the server"
fi
echo "--- crashes"; "$adb" logcat -d -b crash | tail -40
echo "--- player and page"; "$adb" logcat -d | grep -E 'ExoPlayer|chromium|VideoPlus' | tail -40 || true
echo "--- server"; tail -30 "$work/log"
exit 1
