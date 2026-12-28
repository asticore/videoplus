# Coming from Plex

Video Plus does not copy your Plex library for you. You point Video Plus at the same folders. It scans them. Your files stay where they are, and Plex is not changed.

Video Plus can also take over your watch history, ratings and collections from Plex.

## What you keep

- **Your files.** Video Plus reads the same folders. Nothing moves.
- **Watch history, ratings and collections.** Video Plus can copy these from Plex. See below.

## What is different

Some Plex features are not built yet in Video Plus. Check [the Plex feature check](../PLEX.md) before you switch. Examples:

- Plex Home profiles. Planned, not built.
- Live TV and recording. Planned, not built.
- Remote streaming. Video Plus has this through your own domain, a tunnel or Tailscale. The setup is yours to do.

Other features are built but not tested on real devices, such as casting and DLNA.

## Step by step

1. Finish [First run](first-run.md). Create the admin account.
2. Add a library for each Plex library. Use the same folders. See [Libraries and folders](libraries-and-folders.md).
3. Let the scan finish.
4. Bring over your watch history, ratings and collections:
   1. Open the page called **Move from another app**.
   2. Under **Plex and Jellyfin**, choose **Plex**.
   3. Enter the Plex server's address and your Plex token.
   4. Choose what to copy: history, ratings, or collections.
   5. Start the move. It runs in the background.
5. Sign in on your phone or TV app. See [Install the Android app](install/android.md) for the phone app.

Plex is not changed by the move. Check that the move worked by looking at a few titles you watched.

## If something does not match

- If a title is missing after the move, scan its library again. See [Libraries and folders](libraries-and-folders.md).
- Video Plus does not write to Plex during the move. The code says so. Check it yourself before you rely on it.

Not tested yet: the Plex move. The code and screens exist. No one has moved a real Plex library.
