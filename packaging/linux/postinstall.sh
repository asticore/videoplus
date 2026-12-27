#!/bin/sh
set -e
if ! getent passwd videoplus >/dev/null; then
  useradd --system --user-group --home-dir /var/lib/videoplus --shell /usr/sbin/nologin videoplus
fi
# These groups give access to graphics hardware, where they exist.
for group in video render; do
  if getent group "$group" >/dev/null; then usermod -aG "$group" videoplus; fi
done
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  systemctl enable videoplus.service
  systemctl restart videoplus.service
fi
