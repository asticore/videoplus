# Research behind the task list

Checked on 27 December 2026. Items marked "not confirmed" need a second look before anyone relies on them.

## Recommendation

Matt chose this approach on 27 December 2026. See [DECISIONS.md](DECISIONS.md).

Build one new Go program with a built-in Svelte web app and a SQLite database. Use FFmpeg for video, and make AI and yt-dlp optional downloads.

| Approach | For | Against |
|---|---|---|
| **New single program (chosen)** | Lightest to run, one sign-in, one database, native installers | Most work before it matches Plex |
| Extend Jellyfin | Playback, live TV and apps already exist | C# and .NET codebase under GPL-2.0, and every other module still has to be built |
| Bundle the existing apps behind one screen | Fastest first version | Many programs and databases, so not lightweight. Tdarr cannot be bundled |

HolyArrs is a useful precedent. It covers [shows, movies and music](https://forums.unraid.net/topic/201254-support-holyarrs-netflix-style-app-for-shows-movies-and-music-the-whole-arr-stack-in-one-15-mb-container/) in one Go program with Svelte and SQLite, though it is still a beta.

## Closest existing projects

| Project | What it covers | Gap compared with Video Plus |
|---|---|---|
| [Cinephage](https://community-scripts.org/scripts/cinephage) | Radarr, Sonarr, Prowlarr, Bazarr and Overseerr roles, plus [live TV and streaming](https://sourceforge.net/projects/cinephage.mirror/) | Its pages do not mention photos, books, games or conversion. Sources disagree on its licence (MIT or GPL-3.0) |
| HolyArrs (link above) | Sonarr, Radarr, Lidarr, Bazarr, Prowlarr and Seerr roles | Its announcement covers only shows, movies and music |
| [Jellyfin](https://github.com/jellyfin/jellyfin) | Media server, GPL-2.0. [Version 12.0](https://www.notebookcheck.net/Jellyfin-s-new-big-release-reworks-book-support-and-playlists-but-needs-plugins-rebuilt.1392976.0.html) moved books and comics into the server | Does not do the Servarr apps' job |

None of the projects reviewed covers everything on the list.

## Findings by area

**Servarr.** The current apps are [Sonarr, Radarr, Lidarr, Prowlarr and Whisparr](https://github.com/Ravencentric/awesome-arr). [Readarr is retired](https://wiki.servarr.com/en/readarr) because its metadata became unusable. Overseerr and Jellyseerr [merged into Seerr](https://docs.seerr.dev/blog/seerr-release/). Prowlarr's value is [setting up indexers once](https://wiki.servarr.com/en/prowlarr/supported) for every app, which a single program gets for free.

**Plex.** [Plex Pass](https://plex.tv/plans) includes remote streaming, hardware transcoding, downloads, skip intro and credits, and live TV with recording. Remote streaming of personal media needs a paid plan. The free and paid columns of the comparison table could not be read.

**Mobile apps.** Rust and Go servers already copy the Jellyfin API. [Remux](https://raw.githubusercontent.com/lostb1t/remux/main/README.md) says Infuse, Swiftfin and Jellyfin for Android work with it unchanged. This is the project's own claim and was not tested.

**Conversion.** [Tdarr's licence](https://github.com/HaveAGitGat/Tdarr/blob/master/LICENSE.md) prohibits redistribution without written permission. It uses a server with worker nodes and runs FFmpeg or HandBrake, which is a good design to follow.

**Photos.** [Synology Photos](https://www.synology.com/en-global/dsm/7.4/software_spec/synology_photos) has place albums with a map view on mobile, people and subject albums, a shared space, rule-based albums and upload request links. Its face and object recognition is limited to certain NAS models. [Immich](https://immich.app/roadmap) shows that face grouping, plain-language search and text recognition can all run at home.

**Live TV.** [Dispatcharr](https://dispatcharr.github.io/Dispatcharr-Docs) is the feature benchmark: M3U and Xtream sources, guide matching, per-user permissions, recording, and M3U, XMLTV and HDHomeRun outputs. It is AGPL-3.0.

**Games.** [RomM](https://github.com/rommapp/romm) offers browser play, save sync and more than ten metadata providers. It is AGPL-3.0.

**Books.** [Kavita and Komga](https://selfhosting.sh/compare/kavita-vs-komga/) both offer OPDS and per-user progress. Kavita is GPLv3 and Komga is MIT.

**Adult.** [Whisparr](https://github.com/whisparr/whisparr) is GPL-3.0, with one version built around studios and another around scenes. [Stash](https://raw.githubusercontent.com/stashapp/stash/develop/README.md) uses StashDB and community sources for matching.

**YouTube.** yt-dlp [needs an external JavaScript runtime](https://github.com/yt-dlp/yt-dlp/issues/15012) for YouTube. Deno is the recommended one.

**Synology.** DSM 7 packages [must run as a non-root package user](https://help.synology.com/developer-guide/breaking_changes.html), and Package Center warns on every package that is not from Synology.

## Risks to plan around

1. **Size.** This is many products in one. The phases exist so that each one is usable on its own.
2. **App stores.** [Apple's rules](https://developer.apple.com/app-store/review/guidelines/) ban pornographic apps (1.1.4) and saving media from services such as YouTube without authorisation (5.2.3). The 5.2.3 wording came from a summary, so read the original before building the iOS app.
3. **Metadata terms.** TMDB is [free for non-commercial use with attribution](https://developer.themoviedb.org/docs/faq), and does not allow use with pornographic content. Its full terms could not be read. TheTVDB [requires attribution](https://thetvdb.com/api-information) and negotiates licences. If Video Plus will ever charge money, both need a commercial agreement.
4. **Licences.** Copying code from a GPL or AGPL project affects how Video Plus can be licensed. Studying features and writing our own code avoids this.
5. **Legal use.** Video Plus should ship without any sources or content, as Servarr does.
