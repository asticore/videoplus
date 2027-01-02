# Video Plus for Android

Connects to your server, shows its web app, and plays video with the phone's own player. Works on Android 8 and later. It also installs on Android TV, which is untested there.

| File | What it does |
|---|---|
| `MainActivity` | Connecting to a server, the web app, the downloads list |
| `PlayerActivity` | Playing from the server or from the phone, tracks, picture in picture |
| `Server`, `Address` | Finding the server and calling its API |
| `Downloads`, `Progress` | Files kept on the phone, and watch positions to send later |
| `Backup`, `BackupWorker`, `BackupActivity` | Photo backup in the background, and freeing up the space of photos the server has |
| `Tv`, `TvActivity`, `TvPlayerActivity` | Live TV from a provider login kept encrypted on the device |
| `Device` | Tells the server what the phone can play |
| `Subtitles` | Lines subtitles up with a converted stream |

Every area of the web app also works here, because the pages come from the server. `web/src/lib/native.ts` is the only link between the two: it sends Play and Download to the app. Signing in happens on the web page, and the player uses the same session.

## Photo backup

Turn it on under Server, then Photo backup. New photos go to your own space on the server about once an hour, on Wi-Fi unless you choose otherwise. Free up space (Android 11 and later) removes only files the server says it has at that moment, and Android asks before deleting them.

## Live TV on the device

Under Server, then Live TV on this device, a person signs in to their own TV provider with an M3U address or an Xtream login. The app encrypts the login with a key in Android's key store, fetches the channel list itself and plays straight from the provider, so it works without the Video Plus server. There is no guide or recording here. Only http and https channels are listed.

## Installing

Download `videoplus-android-<version>.apk` from a release on the phone and open it. Android asks once to allow installs from the browser.

## Building

Needs JDK 17 or later and the Android SDK.

```sh
./gradlew :app:assembleRelease   # app/build/outputs/apk/release
./gradlew :app:testDebugUnitTest :app:lintRelease
./e2e.sh                         # on a connected phone or emulator
```

## Signing

Android only updates an app when the new version has the same key. Run `./make-key.sh` once to make the key and save it as the repository secrets `ANDROID_KEYSTORE_BASE64` and `ANDROID_KEYSTORE_PASSWORD`. Keep a copy of the key. Without the secrets, the build uses a key made for that one build and adds `-testkey` to the file name. Such an app has to be uninstalled before another one can be installed.
