# Decisions

## 1. Build one new lightweight app (27 December 2026)

**Decided by:** Matt.

**Decision:** Video Plus is a new, single app. It does not extend Jellyfin and does not bundle the existing Servarr apps.

**Why:** It is the only option reviewed that is both lightweight and all in one.

**Cost:** Playback, sorting and live TV all have to be written, so matching Plex takes longest this way.

**Proposed technology, to be proven by F-02 and F-03:** a Go server, a built-in Svelte web app, SQLite, and FFmpeg for video. AI and yt-dlp are optional downloads.

The alternatives are compared in [RESEARCH.md](RESEARCH.md).
