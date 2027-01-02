# Video Plus tasks

One lightweight, self-hosted app that replaces Plex, the Servarr apps, Tdarr, Synology Photos and an IPTV proxy. It covers movies, TV, anime, music, books, photos, games, adult media, YouTube and live TV.

The facts and sources behind these tasks are in [docs/RESEARCH.md](docs/RESEARCH.md).

**How to use this list**

- Tick a box when the task is merged and meets its "done when" line, if it has one.
- Phases are in build order. Each one ends with something you can install and use.
- Refer to tasks by id, for example "start F-03".

**Rules for every task**

- **Lightweight.** One program and one SQLite database. No required second container. Modules that are switched off use no memory and run no jobs. The limits are in F-02.
- **Works like Servarr.** Same ideas and words: root folders, quality profiles, custom formats, monitored items, queue, history, activity.
- **Easy.** A new user gets from install to playing a file without editing a config file.
- **Your sources.** The app ships with no indexers, playlists or content. Users add their own.

## To do by hand

Steps that need the owner: real devices, accounts and keys.

- [ ] **M-08 Try the Jellyfin apps on real devices:** Swiftfin and Infuse on Apple devices, Findroid on Android, and Jellyfin for Android TV. The address to enter is on the "Apps" page. The official Jellyfin phone app is not supported. *Done when:* each app signs in, browses, plays and resumes, and M-01 is ticked.
- [ ] **Android signing key** (once, before the next release): run `brew install gh openssl`, `gh auth login`, then `android/make-key.sh`; back up `~/videoplus-android-key`. Uninstall the test-key app once before installing the next release.
- [ ] **Try the Android app on a real phone:** install the APK from a release, then sign in, play, download and play offline.
- [ ] **Try real movie and show lookups:** add your TMDB and TheTVDB keys, scan a folder, and check the matches, names, and the poster.jpg, fanart.jpg and .nfo files written next to them.
- [ ] **Try the desktop apps:** install on a real Windows PC (and a real Mac once I-03 resumes); check the window opens, video plays full screen, and on the Mac that Use another server connects.
- [ ] **Try search and downloads live:** add a real indexer and download client, grab one movie and one episode, and check they are renamed and moved into the right folders.
- [ ] **Try a real Synology:** install the `.spk`, give `videoplus` access to a shared folder, scan and play (I-05).
- [ ] **Try graphics-card conversion:** on a machine with Intel, NVIDIA, AMD or Apple graphics, play a file that needs converting, including an HDR one (P-04).
- [ ] **Try your own domain and a second computer:** connect the domain, join another computer, and play and convert a file from it.
- [ ] **Try live TV:** add a real channel list and guide, watch, record, and share the list with another player (L-08, L-09).
- [ ] **Try casting and watch together:** Chromecast, AirPlay, DLNA and two viewers at once (P-10).
- [ ] **Try music and reading apps:** a Subsonic app and an OPDS app (M-07).
- [ ] **Try an in-app update:** once two releases exist, update the older one from Settings (I-07).
- [ ] **iPhone and iPad:** install from Safari with Add to Home Screen and try offline playback. A native app needs an Apple developer account (M-02).

## Phase 0: Decisions and foundations

- [x] **F-01 Confirm the approach.** Decided by Matt on 27 December 2026: one new lightweight app. See [docs/DECISIONS.md](docs/DECISIONS.md).
- [x] **F-02 Set the lightweight limits.** Proposed starting targets, to be checked against a first prototype: under 100 MB of memory when idle, under 60 MB download without FFmpeg, start in under 3 seconds, usable on a 2 GB NAS. *Done when:* CI fails a build that exceeds them.
- [x] **F-03 Create the project skeleton.** Server, embedded web app, database migrations, settings, logging, background job queue and module on/off switches.
- [x] **F-04 Set up CI.** Build and test on Linux, Windows and macOS, for x64 and ARM64.
- [ ] **F-05 Pick a licence and check reuse.** Jellyfin is GPL-2.0, Immich and RomM are AGPL-3.0, Whisparr is GPL-3.0 and Tdarr is closed. Decide the licence before copying any code.
- [x] **F-06 Define the shared library model.** One design for items, files, people, tags, collections and watch or read progress across every media type.
- [x] **F-07 Publish a documented API.** REST API with keys, webhooks and live updates, used by the web app and the mobile apps.
- [x] **F-08 Decide who can download releases.** Settled on 28 December 2026: the repository is public, so anyone can download releases and in-app updates need no token.

## Phase 1: Install, accounts and playback

### Installers and releases

- [x] **I-01 Release pipeline.** A version tag builds every installer below, with checksums, and attaches them to a GitHub release.
- [x] **I-02 Windows installer** that runs as a service, with a tray icon.
- [ ] **I-03 macOS app**, signed and notarised, for Apple silicon and Intel. *On hold since 28 December 2026:* no Mac build or test runs, and releases have no `.dmg`. To resume, turn the Mac jobs back on in `.github/workflows/release.yml` and `ci.yml`.
- [x] **I-04 Linux packages:** `.deb`, `.rpm`, a plain archive and a systemd service.
- [ ] **I-08 Desktop app for Mac and Windows** that opens in its own window. *Done when:* the live test under "To do by hand" passes.
- [ ] **I-05 Synology package (`.spk`) for DSM 7.** It must run as a non-root package user. DSM 7 warns on any package that is not from Synology, so document that step.
- [x] **I-06 Docker image** for x64 and ARM64, as the fallback for other NAS brands.
- [x] **I-07 In-app updates** with backup before upgrade and a way to roll back.
- [x] **I-08 First-run wizard:** create the admin, pick folders, choose modules, test playback.

### Accounts and sign-in

- [x] **A-01 Local accounts** with admin, member, child and guest roles.
- [x] **A-02 Easy sign-in:** passkeys, QR or short-code sign-in for TVs, and PIN switching between profiles.
- [x] **A-03 External sign-in** through OpenID Connect, plus optional "Sign in with Plex" to bring existing users over.
- [x] **A-04 Permissions per user:** libraries, modules, age ratings, requests, downloads and bandwidth.
- [x] **A-05 Sharing:** invite links, library sharing and share links with a password and expiry date.
- [x] **A-06 Remote access** that needs no networking knowledge. See N-01 and N-02.
- [x] **A-07 Security basics:** rate limits, two-factor sign-in, session list with sign-out, and an audit log.

### Library and playback (Plex features)

- [x] **P-01 Scan and match** movies and TV, watch folders for changes, and allow manual fixes.
- [x] **P-02 Metadata providers:** TMDB and TheTVDB with the attribution each requires, local NFO files and artwork.
- [x] **P-03 Streaming engine:** direct play first, then remux, then transcode with FFmpeg.
- [ ] **P-04 Hardware transcoding:** Intel, NVIDIA, AMD, Apple and Synology models that support it, with HDR to SDR tone mapping.
- [x] **P-05 Web player:** subtitles, audio tracks, chapters, quality, speed, resume and preview thumbnails.
- [x] **P-06 Home screen:** continue watching, next up, recently added, recommendations and search across all media.
- [x] **P-07 Collections, playlists, watchlist, ratings and multiple versions** of a title.
- [x] **P-08 Skip intro and credits.**
- [x] **P-09 Offline downloads** to phones and tablets, with optional smaller copies.
- [ ] **P-10 Watch together, casting (Chromecast, AirPlay) and DLNA.**
- [x] **P-11 Trailers, extras and theme music.**
- [x] **P-12 Parental controls** using age ratings and labels.
- [x] **P-13 Statistics:** who is watching, history and bandwidth, like Tautulli.
- [x] **P-14 Plex parity checklist.** List every feature on the Plex plans page and mark it done, planned or not wanted. The page's comparison table could not be read automatically, so check it by hand.

### Domain and connected computers

One main host has the accounts and the web app. Other people's computers can join it to share their files, and separate machines can do the converting.

- [x] **N-01 Your own domain.** Enter a domain, get step-by-step DNS help, automatic HTTPS and a test that it works from outside.
- [x] **N-02 Other ways to reach the host** when ports cannot be opened: a reverse proxy, Cloudflare Tunnel or Tailscale.
- [x] **N-03 Join a computer** with a one-time code. It connects out to the main host, so its owner opens no ports.
- [x] **N-04 Share files from a joined computer.** Its owner picks the folders on that computer, and only those can be read. Its titles appear in libraries on the main host.
- [x] **N-05 Play files from a joined computer,** including converting them on the main host when needed.
- [x] **N-06 Converting on another computer.** Join a machine as a worker so conversion does not slow down the storage machine.
- [x] **N-07 Computers page:** online or offline, version, what each one shares or does, rename, pause and remove.
- [x] **N-09 Copies between linked servers.** A server fetches titles from another owner's server for its own people, within the libraries, weekly amount and speed that owner allows. Members ask and an admin allows it.
- [x] **N-10 Copies through a chain of linked servers.** A title comes hop by hop from a server that is not linked to yours. The far owner and every owner between have to allow it.
- [x] **N-10 Download limits:** GB in 7 days for each person, and for each linked server.
- [x] **N-08 Safe by default:** each computer has its own revocable key, all traffic is encrypted, and a joined computer cannot see other people's files or accounts.

## Phase 2: Servarr features in one place

### Shared engine

- [x] **S-01 Indexers (replaces Prowlarr).** Torznab and Newznab sources set up once and used by every module, with per-indexer limits, proxies, health and statistics. Sources can be taken over from Prowlarr or Jackett, or be an RSS feed or the Internet Archive, and a table shows which library has none yet.
- [x] **S-02 Download clients.** qBittorrent, Transmission, Deluge, rTorrent, SABnzbd, NZBGet, aria2, Synology Download Station, and any other program through a folder. Pausing, queue order, file choice, speed limits, trackers and sharing goals work from the Downloads page. Torrents also work with no other program, through the built-in downloader.
- [x] **S-03 Release parser** for titles, seasons, anime numbering, quality, language and group. *Done when:* it passes a large test set of real release names.
- [x] **S-04 Decision engine:** quality profiles, custom formats with scores, delay and release profiles, cutoffs and upgrades.
- [x] **S-05 Search:** automatic, manual and RSS, with a clear reason for each rejected release. The Search page looks for anything, also what nobody follows.
- [x] **S-06 Import and sort files:** hardlink, copy or move, naming tokens with a live preview, archive extraction, permissions and a recycle bin.
- [x] **S-07 Sort an existing messy folder.** Show a dry run first and allow undo.
- [x] **S-08 Queue, history, blocklist, failed download handling, calendar and wanted list.**
- [x] **S-09 Import lists** from Trakt, IMDb, TMDB, Plex watchlist, AniList and MyAnimeList.
- [x] **S-10 Notifications:** Discord, Telegram, email, ntfy, Pushover, Slack and webhooks.

### Each app covered

- [x] **S-11 Movies (replaces Radarr).**
- [x] **S-12 TV (replaces Sonarr)**, with season packs and daily shows.
- [x] **S-13 Anime (Sonarr's anime mode and more):** absolute numbering, AniDB or AniList matching, and separate sub and dub preferences.
- [x] **S-14 Music (replaces Lidarr):** MusicBrainz matching, a music player, lyrics and gapless playback.
- [ ] **S-15 Books (replaces the retired Readarr).** See B-01 to B-05.
- [x] **S-16 Adult (replaces Whisparr).** See X-01 to X-04.
- [x] **S-17 Subtitles (replaces Bazarr):** find, score, sync and upgrade subtitles.
- [x] **S-18 Requests (replaces Seerr):** discover, request, approve, and set limits per user.
- [x] **S-19 Quality presets (replaces Recyclarr):** one-click profiles that can stay in sync with TRaSH Guides.
- [x] **S-20 Cleanup (replaces Maintainerr and Decluttarr):** rules for watched or stale items and stuck downloads. Always preview before deleting.

### Moving over and connecting

- [x] **S-21 Import from existing apps:** settings, profiles, monitored items and history from Sonarr, Radarr, Lidarr, Prowlarr, Whisparr and Bazarr.
- [x] **S-22 Import from Plex and Jellyfin:** users, watch history, collections and ratings.
- [x] **S-23 Servarr-compatible API** for Sonarr and Radarr calls, so tools such as nzb360 and Ruddarr can connect.
- [x] **S-24 Links to other platforms:** Trakt, Last.fm, Discord, Home Assistant, and keeping an existing Plex, Jellyfin or Emby server updated.
- [x] **S-25 Every page of Sonarr, Radarr and Whisparr:** compared in docs/SERVARR.md, with what was missing added: custom filters, bulk changes, rematch, bulk rename and folder moves with undo, library import, collections and automatic tags.

## Phase 3: Mobile and TV apps

- [ ] **M-01 Jellyfin-compatible API** so apps such as Swiftfin, Findroid and Infuse can play from the server before our own apps exist. *Done when:* each supported app passes a sign-in, browse, play and resume test.
- [ ] **M-02 iPhone and iPad app:** browse, play, offline downloads, photo backup and server management.
- [ ] **M-03 Android app** with the same features. *So far:* connect, sign in, browse, manage the server, play, and download to watch offline, installed from an APK on each release. It backs up photos in the background and frees up their space.
- [ ] **M-04 TV apps:** Android TV and Google TV first, then Apple TV, then Samsung, LG and Roku.
- [x] **M-05 Installable web app** with notifications.
- [ ] **M-06 App store plan.** Apple bans pornographic apps (1.1.4) and unauthorised saving of media from services such as YouTube (5.2.3). Keep adult media and YouTube downloads out of the iOS app and available in the web app.
- [ ] **M-07 Other open protocols:** Subsonic for music apps and OPDS for reading apps. *So far:* both work in tests, not yet tried with real apps. Subsonic has no playlists, stars or ratings.

## Phase 4: Photos

- [x] **H-01 Photo library** with a fast timeline, RAW, HEIC, Live Photos and video.
- [x] **H-02 Map view like Synology Photos.** Show photos on a world map, group them as you zoom, open a place to see its photos, and filter by date or person. Include place albums by country and city, and let users fix a missing location.
- [ ] **H-03 Phone backup** in the background, with a way to free up space on the phone. Backup from the Android app, over WebDAV with apps such as PhotoSync, and in the web page. The iPhone app (M-02) is still to come.
- [x] **H-04 AI detection:** faces grouped into people, objects and scenes, and text in photos. It runs on your own hardware.
- [x] **H-05 Plain-language search**, such as "dog on a beach".
- [x] **H-06 Keep AI light.** Make it an optional download that runs only while there is work, uses a GPU if present, and can run on another computer.
- [x] **H-07 Personal and shared spaces per account**, with partner sharing and shared albums.
- [x] **H-08 Albums:** manual, automatic by rule, memories, and upload request links.
- [x] **H-09 Find duplicates and similar shots,** with review before deleting.
- [x] **H-10 Import** from Synology Photos, Google Takeout, iCloud exports and Immich.
- [x] **H-11 Private map tiles.** Choose a map source that allows this use, and offer an offline option so photo locations are not sent to a third party.

## Phase 5: Conversion and compression (Tdarr features)

Tdarr's licence bans redistribution without written permission, so this is our own feature built on FFmpeg.

- [x] **T-01 Conversion rules:** choose the codec, quality, size limit, audio and subtitle tracks per library.
- [x] **T-02 Presets** such as "save space" and "plays everywhere", with a simple flow editor for advanced users.
- [x] **T-03 Safe replacement:** check the new file, compare quality and size, keep the original until it passes, and allow undo.
- [x] **T-04 Share the work** between the workers joined in N-06, with a limit for each.
- [x] **T-05 Schedules and limits:** quiet hours, pause while someone is streaming, and CPU or GPU limits.
- [x] **T-06 Health check** that finds corrupt files and can request a replacement.
- [x] **T-07 Space saved dashboard.**
- [x] **T-08 Optional link to an existing Tdarr install** for people who already run it.

## Phase 6: Live TV and IPTV

- [x] **L-01 Add sources** by M3U web address, M3U file or Xtream login.
- [x] **L-02 TV guide** from XMLTV, with automatic channel matching.
- [x] **L-03 Channel editor:** groups, order, logos, numbers, hiding and merging duplicates with fallback.
- [x] **L-04 Share lists.** Share a curated channel list with other users by link or subscription. Remove private logins from shared lists by default.
- [x] **L-05 Live player** with fast channel changes, pause, rewind and catch-up.
- [x] **L-06 Recording:** one-off and series, with optional ad skipping.
- [x] **L-07 Connection limits** per source and a dead channel check.
- [ ] **L-08 Outputs:** M3U, XMLTV and HDHomeRun emulation for Plex, Jellyfin and other players. *So far:* built as shared lists, not yet tried with Plex, Jellyfin or Emby.
- [ ] **L-09 Aerial tuners** through HDHomeRun. *So far:* found on the network and added as a source, not yet tried with a real tuner.

## Phase 7: Books, games, YouTube and adult

### Books, comics and audiobooks

- [x] **B-01 Library** for EPUB, PDF, CBZ, CBR and audiobook files.
- [x] **B-02 Readers:** ebook, comic and manga (including right to left), and an audiobook player with chapters and a sleep timer.
- [x] **B-03 Progress sync** across devices, including KOReader.
- [x] **B-04 Find and monitor** authors and series. Readarr was retired because its metadata broke, so support more than one source from the start.
- [x] **B-05 Send to an e-reader** by email.

### Games

- [x] **G-01 Game library** with artwork and details from IGDB and similar sources.
- [x] **G-02 Play retro games in the browser** with saves that sync. Users supply their own games and BIOS files.
- [x] **G-03 Links to Steam, GOG, Epic and Playnite** to show owned games in one place.
- [x] **G-04 Monitor and organise** game files with the same engine as other media.

### YouTube

- [x] **Y-01 Link channels and playlists,** with subscriptions and new video alerts.
- [x] **Y-02 Watch in the app** through the official embedded player.
- [x] **Y-03 Download with yt-dlp:** quality, audio only, subtitles, chapters and automatic channel rules. Off by default, with a notice about YouTube's terms and copyright.
- [x] **Y-04 Keep downloads working.** yt-dlp now needs a JavaScript runtime such as Deno for YouTube. Install both only when this module is on, and update them separately from the app.
- [x] **Y-05 Keep or delete rules,** such as "last 20 videos" or "delete after watching".

### Adult

- [x] **X-01 Off by default,** enabled by an admin and allowed per account, behind a separate PIN.
- [x] **X-02 Fully separate** from home screens, search, history, notifications and recommendations for everyone else.
- [x] **X-03 Scenes, performers and studios,** matched through StashDB and similar databases. TMDB's terms do not allow its data to be used with pornographic content.
- [x] **X-04 Monitor and organise** scenes and studios, as Whisparr does.

## Phase 8: Polish and launch

- [x] **Z-01 Backup and restore** of the whole app in one file.
- [x] **Z-02 Health page** that explains each problem and offers a fix.
- [ ] **Z-03 Plugins** for extra metadata sources, indexers and notifications.
- [ ] **Z-04 Accessibility and translations.**
- [x] **Z-05 Large library test:** 100,000 items and 500,000 photos within the F-02 limits. Run `scripts/large-test.py`.
- [x] **Z-06 Security review** before the first public release.
- [x] **Z-07 User guide** with an install page for each platform and "coming from Plex or Sonarr" guides.
- [ ] **Z-08 Harden sign-in behind a proxy.** A reverse proxy on the same computer that sends no X-Forwarded-For makes internet visitors count as local. Also consider a per-account limit on wrong codes.
- [ ] **Z-09 Rename playcraft.**
