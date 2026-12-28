# Plex feature parity

This checks Video Plus against the features on the Plex plans page (https://www.plex.tv/plans) and the Plex support article on free and paid features (https://support.plex.tv/articles/202526943-plex-free-vs-paid/).
The plans page comparison table could not be read: its text lost the column headers, so tiers are not mapped row by row. Tier notes come only from the support article and the plans page body.
Done means code exists under internal or web/src. Planned ids are task ids from TASKS.md.

## Playback

| Feature | Video Plus | Note |
|---|---|---|
| Stream on your local network | Done | Direct play and streaming from the server (P-03, P-05). Free on Plex. |
| Stream from anywhere | Done | Own domain, tunnel or Tailscale (N-01, N-02). |
| Skip intro and credits | Done | internal/watching/markers.go and sound.go. Plex Pass. |
| Trailers, extras and theme music | Done | internal/watching/extras.go. Plex Pass for streaming trailers and extras. |
| Download for offline, smaller copies | Done | internal/watching/copies.go. Downloads are Plex Pass per the plans page body. |
| Watch together | Done | internal/watching/together.go. Rooms are held in memory. |
| Casting (AirPlay, Chromecast) | Done | internal/watching/cast.go. MP4, MKV and WebM files as they are. Not tried on real devices. |
| DLNA | Done | internal/dlna. Off until an admin picks libraries. Not tried on a real television. |
| Hardware transcoding | Partly | Conversion uses NVENC, QSV, VAAPI, VideoToolbox and AMF (internal/convert/plan.go). Live streaming transcode is P-04. Plex Pass per support article. |
| HDR to SDR tone mapping | Planned (P-04) | Convert rules keep, skip or convert HDR (internal/convert/rules.go). Plex Pass per support article. |
| Rewind on resume | Partly | Resume exists. No rewind setting found. |
| Customize autoplay | Not planned | Not in TASKS.md. No setting found. |
| Voice control | Not planned | Not in TASKS.md. No code found. |
| Skip ads in DVR recordings | Planned (L-06) | L-06 includes optional ad skipping. Plex Pass per support article for DVR. |
| Tags and metadata edits | Partly | Metadata providers exist (P-02). Manual fixes are P-01. No tag code found. |

## Library and collections

| Feature | Video Plus | Note |
|---|---|---|
| Personal media collections | Done | internal/watching/lists.go, kind collection. |
| Playlists, including video playlists | Done | internal/watching/lists.go, kind playlist. |
| Watchlist | Done | internal/watching/lists.go. One list for each person. |
| Ratings | Done | internal/watching/lists.go, per item for each person. |
| Recommendations | Done | internal/watching/lists.go, based on genres of finished titles. |
| Multiple cuts or versions of a title | Done | internal/library/routes.go lists versions. internal/video/names.go reads external cuts. |
| Artwork and bios | Done | internal/metadata and internal/library/artwork.go (P-02). |
| Watchlist URL | Not planned | No shareable watchlist link found. |

## Watch statistics and server

| Feature | Video Plus | Note |
|---|---|---|
| Watch statistics | Done | internal/watching/stats.go. |
| Server monitoring (Plex Dash) | Partly | Health page in web/src/pages/settings. Plex Dash is a Plex Labs app for Plex Pass. History and who is watching are in Statistics. |
| Webhooks | Done | internal/server/webhooks.go, signed with HMAC. |
| Encrypted connection | Done | HTTPS on your own domain (internal/computers/address.go) and TLS for joined computers. |
| Maximum upload bandwidth and stream caps | Planned (A-04) | Per-user limits. |
| Customize feature access and sharing | Planned (A-04) | Per-user permissions. |
| Plex Home managed accounts | Planned (A-02) | Local accounts exist (A-01). Profile switching is A-02. |
| Library access for friends and family | Partly | Libraries have a private flag (internal/library/library.go). Invite and share links are A-05. |
| Others stream from your server | Planned (A-05) | Sharing with other users. |
| Parental controls | Planned (P-12) | Age ratings are read (internal/arr/kind.go) but not enforced. |
| Plex Pass colour themes | Not planned | Not in TASKS.md. |
| Early access and promos | Not planned | Not in TASKS.md. Plex Pass per support article for early features. |

## Mobile, music and live TV

| Feature | Video Plus | Note |
|---|---|---|
| Plex mobile apps | Partly | Android APK exists, photo backup pending (M-03). iPhone and iPad app is M-02. Plex Pass unlocks the mobile apps per support article. |
| Music streaming to a music app | Done | Subsonic apps (M-07), internal/music/subsonic.go. Not tried with real apps. Basic Plexamp use is free on Plex per support article. |
| Lyrics | Planned (S-14) | Plex uses LyricFind, Plex Pass per support article. |
| Sonic analysis and radio | Not planned | Not in TASKS.md. Plex Pass per support article. |
| Live TV | Planned (L-05) | Sources are L-01 and the guide is L-02. |
| DVR recording | Planned (L-06) | Plex Pass per support article. |
| Tuner support | Planned (L-09) | Via HDHomeRun. |
