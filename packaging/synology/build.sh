#!/usr/bin/env bash
# Builds a DSM 7 package: build.sh VERSION BUILD_NUMBER GOARCH BINARY OUT_DIR FFMPEG_DIR
set -euo pipefail
version=$1 build=$2 goarch=$3 binary=$4 out=$5 ffmpeg=$6
here=$(cd "$(dirname "$0")" && pwd)
case $goarch in
  amd64) arch="x86_64" ;;
  arm64) arch="rtd1296 rtd1619 rtd1619b armada37xx" ;;
  *) echo "no Synology models use $goarch" >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work"/{target/bin,target/ui/images,target/port,spk/conf} "$out"

install -m 755 "$binary" "$work/target/bin/videoplus"
mkdir -p "$work/target/lib/videoplus"
cp -p "$ffmpeg"/* "$work/target/lib/videoplus/"
for size in 16 24 32 48 64 72 256; do cp "$here/../icons/$size.png" "$work/target/ui/images/videoplus_$size.png"; done
cat >"$work/target/ui/config" <<'JSON'
{".url": {"com.github.asticore.videoplus": {
  "type": "url", "title": "Video Plus", "desc": "Your media", "icon": "images/videoplus_{0}.png",
  "protocol": "http", "port": "8990", "url": "/", "allUsers": true}}}
JSON
cat >"$work/target/port/videoplus.sc" <<'SC'
[videoplus]
title="Video Plus"
desc="Video Plus web app"
port_forward="yes"
dst.ports="8990/tcp"
SC
tar="tar --owner=0 --group=0 --sort=name"
$tar -czf "$work/spk/package.tgz" -C "$work/target" bin lib port ui

cat >"$work/spk/INFO" <<INFO
package="videoplus"
version="${version%%-*}-$build"
os_min_ver="7.0-40000"
displayname="Video Plus"
description="One lightweight app for your movies, TV and the rest of your media."
arch="$arch"
maintainer="Video Plus"
adminprotocol="http"
adminport="8990"
adminurl="/"
checkport="no"
dsmuidir="ui"
dsmappname="com.github.asticore.videoplus"
extractsize="$(du -sk "$work/target" | cut -f1)"
checksum="$(md5sum "$work/spk/package.tgz" | cut -d' ' -f1)"
INFO
echo '{"defaults": {"run-as": "package"}}' >"$work/spk/conf/privilege"
# data-share gives the package user read and write access to the shared folders
# named on the setup page, creating any that are missing. DSM fills in {{...}}.
cat >"$work/spk/conf/resource" <<'JSON'
{"port-config": {"protocol-file": "port/videoplus.sc"},
 "data-share": {"shares": [
  {"name": "{{wizard_video}}", "permission": {"rw": ["videoplus"]}},
  {"name": "{{wizard_music}}", "permission": {"rw": ["videoplus"]}},
  {"name": "{{wizard_photo}}", "permission": {"rw": ["videoplus"]}}]}}
JSON
# The same page on install and on update: an update without it would leave the names empty.
mkdir "$work/spk/WIZARD_UIFILES"
cp "$here/wizard/upgrade_uifile.sh" "$work/spk/WIZARD_UIFILES/install_uifile.sh"
cp "$here/wizard/upgrade_uifile.sh" "$work/spk/WIZARD_UIFILES/upgrade_uifile.sh"
chmod 755 "$work/spk/WIZARD_UIFILES/"*
cp -r "$here/scripts" "$work/spk/scripts"
chmod 755 "$work/spk/scripts/"*
cp "$here/../icons/64.png" "$work/spk/PACKAGE_ICON.PNG"
cp "$here/../icons/256.png" "$work/spk/PACKAGE_ICON_256.PNG"
$tar -cf "$out/videoplus-$version-synology-dsm7-${goarch/amd64/x64}.spk" -C "$work/spk" INFO PACKAGE_ICON.PNG PACKAGE_ICON_256.PNG conf package.tgz scripts WIZARD_UIFILES
