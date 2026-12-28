#!/usr/bin/env bash
# Builds "Video Plus.app" and a .dmg on a Mac: build.sh VERSION AMD64_BINARY ARM64_BINARY OUT_DIR
# Set SIGN_IDENTITY, and NOTARY_KEY, NOTARY_KEY_ID and NOTARY_ISSUER, to sign and notarise.
set -euo pipefail
version=$1 amd=$2 arm=$3 out=$4
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
app="$work/dmg/Video Plus.app/Contents"
mkdir -p "$app/MacOS" "$app/Resources" "$work/icon.iconset" "$out"

lipo -create -output "$app/MacOS/videoplus" "$amd" "$arm"
for arch in x86_64 arm64; do
  swiftc -O -target "$arch-apple-macos13.0" -o "$work/menu-$arch" "$here/App.swift"
done
lipo -create -output "$app/MacOS/VideoPlusMenu" "$work/menu-x86_64" "$work/menu-arm64"
chmod +x "$app/MacOS/"*

for size in 16 32 128 256 512; do
  sips -z $size $size "$here/../icons/1024.png" --out "$work/icon.iconset/icon_${size}x${size}.png" >/dev/null
  sips -z $((size * 2)) $((size * 2)) "$here/../icons/1024.png" --out "$work/icon.iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns -o "$app/Resources/icon.icns" "$work/icon.iconset"

cat >"$app/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.github.asticore.videoplus</string>
<key>CFBundleName</key><string>Video Plus</string>
<key>CFBundleExecutable</key><string>VideoPlusMenu</string>
<key>CFBundleIconFile</key><string>icon</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>${version%%-*}</string>
<key>CFBundleVersion</key><string>${version%%-*}</string>
<key>LSMinimumSystemVersion</key><string>13.0</string>
<key>LSUIElement</key><true/>
<key>NSAppTransportSecurity</key><dict><key>NSAllowsArbitraryLoadsInWebContent</key><true/><key>NSAllowsLocalNetworking</key><true/></dict>
<key>NSLocalNetworkUsageDescription</key><string>Video Plus connects to your media server on your network.</string>
</dict></plist>
PLIST

sign=(codesign --force --sign "${SIGN_IDENTITY:--}")
[[ -n ${SIGN_IDENTITY:-} ]] && sign+=(--options runtime --timestamp)
"${sign[@]}" "$app/MacOS/videoplus"
"${sign[@]}" "$work/dmg/Video Plus.app"
codesign --verify --deep --strict "$work/dmg/Video Plus.app"

ln -s /Applications "$work/dmg/Applications"
dmg="$out/videoplus-$version-macos.dmg"
# The runner's indexer sometimes holds the folder, and hdiutil then says "Resource busy".
for try in 1 2 3 4 5; do
  hdiutil create -ov -volname "Video Plus" -srcfolder "$work/dmg" -format UDZO "$dmg" && break
  [[ $try == 5 ]] && exit 1
  sleep $((try * 5))
done
if [[ -n ${NOTARY_KEY:-} ]]; then
  "${sign[@]}" "$dmg"
  xcrun notarytool submit "$dmg" --key "$NOTARY_KEY" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER" --wait
  xcrun stapler staple "$dmg"
fi
