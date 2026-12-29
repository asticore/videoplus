# Installing Video Plus

Download the file for your system from the Releases page, install it, then open `http://localhost:8990` (or your NAS's address with `:8990`). The first page creates your account and picks your folders.

| System | File | FFmpeg |
|---|---|---|
| Windows 10 or later | `windows-x64-setup.exe` | included |
| macOS 13 or later (not built for now) | `macos.dmg` | `brew install ffmpeg` |
| Debian, Ubuntu, Raspberry Pi OS | `.deb`: `sudo apt install ./file.deb` | included (not on 32-bit ARM, where it is installed with it) |
| Fedora and similar | `.rpm`: `sudo dnf install ./file.rpm` | included (not on 32-bit ARM) |
| Synology, DSM 7 | `.spk` for x64 or arm64 | included |
| Docker, other NAS brands | `ghcr.io/asticore/videoplus` | included |
| Android 8 or later, to watch from your server | `videoplus-android-<version>.apk` | not needed |

FFmpeg converts files a device cannot play. Without it, files the device already understands still play. Video Plus finds it without a restart.

## Add a computer to someone's server
Install Video Plus on that computer the same way. On the first page, choose Add this computer to someone's server and paste the join link from the main server's Settings, Computers. Then pick the folders to share, or let it convert files. The same address, `http://localhost:8990`, shows this page later, and has a button to leave the server.

On a NAS or another computer without a screen, the browser you set it up with can open the page again. Another browser needs the page code from the Video Plus log. `videoplus join --help` shows how to do all of this without a browser.

## Downloading

Video Plus downloads torrents itself, so no other program is needed. Switch on Find and download in Settings, then add a source (an indexer) to search. Files are saved in `downloads` in the Video Plus data folder; to use a bigger disk, change the folder on the built-in downloader under Settings, Downloads.

Torrent traffic goes out from your own internet address. Video Plus does not include a VPN.

For Usenet, or to keep using qBittorrent, Transmission, Deluge, rTorrent, SABnzbd, NZBGet or Synology Download Station, add that program in the same place.

## Windows
The server runs as a service, so it starts with the computer. Video Plus in the Start menu opens it in its own window, and so does the icon by the clock. The service has its own limited account. The installer offers to give it your Videos, Music and Pictures folders. To use another folder it cannot open, give `NT SERVICE\VideoPlus` access under that folder's Properties, Security. The installer is not signed yet, so Windows shows a warning: choose More info, then Run anyway.

## macOS
New releases have no Mac app for now. It will come back later.

Drag the app to Applications and open it. It opens in its own window and keeps an icon in the menu bar. To watch from another computer's server, choose Use another server in that menu. It is not notarised yet, so the first time, allow it in System Settings, Privacy & Security.

## Linux
On x64 and arm64 it needs a glibc system such as Debian, Ubuntu or Fedora, not Alpine.

The service is called `videoplus` and runs as a user of the same name. Give that user access to your media, for example `sudo usermod -aG yourgroup videoplus` and then `sudo systemctl restart videoplus`. Options go in `/etc/default/videoplus`, such as `VIDEOPLUS_ADDR=:9000`.

## Synology
1. In Package Center, choose Manual Install and pick the `.spk`. Use arm64 for models with a Realtek or Marvell processor, and x64 for Intel or AMD. DSM warns about every package that is not from Synology.
2. The installer asks for your movie, music and photo shared folders and gives Video Plus read and write access to them. A folder that does not exist is created. For any other folder, open Control Panel, Shared Folder, edit it, and under Permissions choose System internal user and give `videoplus` access.

This package has not been tested on a real Synology yet.

## Android phones and tablets
Open the `.apk` on the phone. Android asks once to allow installs from your browser, because the app does not come from the Play Store. Then enter your server's address, such as `192.168.1.20`, and sign in.

## Docker
```
docker run -d --name videoplus -p 8990:8990 -v ./config:/config -v /path/to/media:/media ghcr.io/asticore/videoplus
```
It runs as user 1000, so `config` must belong to that user. Add `--user` to change it. The setup page asks for a code when you open it from another device: find it with `docker logs videoplus`.

## Updating
Open Settings, Updates. Video Plus downloads the newest version, checks it, backs up your data, and starts again. The installed program stays as it is: the new one is kept in the data folder, so no administrator password is needed on any system. If the new version does not start, the one before comes back by itself. You can also go back one version from the same page.

**Install updates automatically** is on unless you switch it off there. Video Plus looks every day, and a minute or so after it starts. It installs at about 03:00 by the server's clock, or at the hour you choose, and only when nobody has used it for 15 minutes and nothing is recording, converting or downloading. After three days of missed nights it takes the next quiet time. A version that was undone is not installed automatically again. This works with the Synology package, the Linux packages, the Windows service and Docker, as long as programs may be run from the data folder. A test version is offered newer test versions unless you say otherwise. In Docker the clock is UTC unless you set `TZ`.

No GitHub access token is needed, because the releases are public. The page has a field for one in case you point it at private releases. Anyone who has a backup of your data has a saved token too.

An update changes Video Plus itself. It does not change FFmpeg, the tray icon, the menu bar app or the Android app: run the new installer now and then for those. Installing a newer version that way replaces what was downloaded. Computers that joined your server are updated with their installers.

`VIDEOPLUS_UPDATE_SOURCE` points the page at releases published somewhere that answers like GitHub.

## Making a release
Push a tag such as `v1.2.3`, or `v1.2.3-beta.1` for a test version, or publish a new release with such a tag on the Releases page. `.github/workflows/release.yml` builds and tests everything and publishes it with checksums. The Android app needs a signing key, which `android/README.md` explains how to make once.
