#!/bin/sh
set -e
# An upgrade also runs this script; only stop when the package is going away.
case "$1" in
  remove | 0) if [ -d /run/systemd/system ]; then systemctl disable --now videoplus.service; fi ;;
esac
