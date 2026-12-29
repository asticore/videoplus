#!/bin/sh
# The setup page shown on update. It starts with the folders chosen last time.
# DSM reads the page from $SYNOPKG_TEMP_LOGFILE.
saved="${SYNOPKG_PKGVAR:-/var/packages/videoplus/var}/folders"

field() { # key label default
  value=$(sed -n "s/^$1=//p" "$saved" 2>/dev/null | head -n 1)
  printf '{"key": "%s", "desc": "%s", "defaultValue": "%s", "validator": {"allowBlank": false, "regex": {"expr": "/^[^\\\\/:*?\\"<>|]+$/", "errorText": "Type the name of a shared folder, without slashes."}}}' \
    "$1" "$2" "${value:-$3}"
}

page() {
  printf '[{"step_title": "Your media folders", "items": [{"type": "textfield", '
  printf '"desc": "Video Plus gets read and write access to these shared folders. Type the names your NAS uses. A folder that does not exist is created. You can give access to more folders later in Control Panel, Shared Folder.", '
  printf '"subitems": ['
  field wizard_video "Movies and TV" video
  printf ', '
  field wizard_music "Music" music
  printf ', '
  field wizard_photo "Photos" photo
  printf ']}]}]\n'
}

page >"${SYNOPKG_TEMP_LOGFILE:-/dev/stdout}"
