# Install the Android app

The Android app is an `.apk` file. It is not on the Play Store. It shows your Video Plus server. It does not hold your media.

Android 8 or later.

1. Download `videoplus-android-<version>.apk` from the Releases page on the phone.
2. Open the file.
3. Android asks once if your browser may install apps. Allow it.
4. Enter your server's address, such as `192.168.1.20`.
5. Sign in with your Video Plus email address and password.

The server must be running and reachable from the phone. Set up the server first.

## Live TV without the server

You can watch your own TV provider straight from the phone.

1. Open Server, then **Live TV on this device**.
2. Enter the address of your channel list. For an Xtream login, enter the server, user name and password.
3. Pick a channel.

The login is stored encrypted on the phone only. **Sign out** erases it. There is no guide or recording here.

## Other phone and TV apps

Video Plus also answers like Jellyfin, Sonarr and Radarr. Apps made for those can sign in too:

- TV and phone apps that use the Jellyfin API can sign in with a code. The app shows the code. You approve it in Video Plus.
- Sonarr and Radarr apps use the server's address with `/api/arr/sonarr` or `/api/arr/radarr`. Make a key under your account.

Not tested yet. The code says these apps should work. No one has run them against Video Plus.

## Next

[First run](../first-run.md).

Not tested yet on a real phone.
