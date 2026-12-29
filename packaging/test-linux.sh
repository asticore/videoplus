#!/usr/bin/env bash
# Installs the .deb and runs the Synology package's scripts. For throwaway Linux machines only.
set -euo pipefail
cd "$(dirname "$0")/.."
answers() { curl -fs --retry 20 --retry-delay 1 --retry-all-errors http://127.0.0.1:8990/api/status; echo; }

if [[ -d /run/systemd/system ]]; then
  sudo dpkg -i dist/release/*-linux-x64.deb
  answers
  [[ $(ps -o user= -C videoplus) == videoplus ]]
  [[ $(sudo stat -c %a /var/lib/videoplus) == 700 ]]
  /usr/lib/videoplus/ffmpeg -hide_banner -version
  /usr/lib/videoplus/ffprobe -hide_banner -version
  sudo dpkg -i dist/release/*-linux-x64.deb
  answers
  sudo dpkg -r videoplus
  if systemctl is-active videoplus; then echo "still running after removal" >&2; exit 1; fi
fi

nas=$(mktemp -d)
mkdir "$nas/pkg" "$nas/target" "$nas/var"
tar -xf dist/release/*synology*x64.spk -C "$nas/pkg"
tar -xf "$nas/pkg/package.tgz" -C "$nas/target"
export SYNOPKG_PKGDEST=$nas/target SYNOPKG_PKGVAR=$nas/var
ctl="$nas/pkg/scripts/start-stop-status"
"$nas/target/lib/videoplus/ffmpeg" -hide_banner -version
"$nas/target/lib/videoplus/ffprobe" -hide_banner -version

# The setup page offers the usual names first, then the ones chosen last time.
SYNOPKG_TEMP_LOGFILE=$nas/page "$nas/pkg/WIZARD_UIFILES/install_uifile.sh"
python3 -c 'import json,sys; f=json.load(open(sys.argv[1]))[0]["items"][0]["subitems"]; assert [i["defaultValue"] for i in f]==["video","music","photo"]' "$nas/page"
wizard_video="My Films" wizard_music=music wizard_photo=photo "$nas/pkg/scripts/postinst"
SYNOPKG_TEMP_LOGFILE=$nas/page "$nas/pkg/WIZARD_UIFILES/upgrade_uifile.sh"
python3 -c 'import json,sys; assert json.load(open(sys.argv[1]))[0]["items"][0]["subitems"][0]["defaultValue"]=="My Films"' "$nas/page"
if "$ctl" status; then exit 1; elif [[ $? != 3 ]]; then exit 1; fi
"$ctl" start
answers
"$ctl" status
"$ctl" stop
if "$ctl" status; then echo "still running after stop" >&2; exit 1; fi
echo "The Linux and Synology packages work."
