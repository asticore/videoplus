# Coming from Sonarr and Radarr

Video Plus can take over what Sonarr, Radarr, Lidarr, Whisparr, Prowlarr and Bazarr were set up with. It reads their settings through their APIs. It does not change them. You can keep running them while you test.

## What can move

Video Plus shows you a list first. You choose which parts to take. The parts are:

- **Titles.** The shows and films you follow.
- **Profiles.** Quality profiles.
- **Sources.** Indexers.
- **Clients.** Download clients.
- **Rules.** Rules for what to keep.
- **Naming.** Naming settings.
- **History.**
- **Languages.**

## Step by step

1. Finish [First run](first-run.md). Create the admin account. Only an admin can start a move.
2. Open the page called **Move from another app**.
3. Enter the address and API key of your Sonarr or Radarr. Find the key in that app's settings.
4. Run the preview. Video Plus reads the app and lists what it found. Nothing is changed yet.
5. Match each folder of theirs to a folder of yours. Check each match. Fix any that is not clear.
6. Choose the parts to take. Tick **Search for what is missing after the move** if you want Video Plus to search for missing files.
7. Start the move. It runs in the background.

## Apps that talk to Sonarr or Radarr

Apps made for Sonarr and Radarr can also connect, if you prefer one. Give them the server's address with `/api/arr/sonarr` or `/api/arr/radarr`. Make a key under your account.

Not tested yet: the move, and the phone apps. The code exists. No one has moved a real Sonarr or Radarr setup.

## What to check afterwards

- Open a few shows and films. Check that the folders are right.
- Run a scan on each library. See [Libraries and folders](libraries-and-folders.md).
- Keep Sonarr and Radarr running until you trust the move. The move does not change them, but you may still want them.
