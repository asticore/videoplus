CREATE TABLE youtube_sources (
  id             INTEGER PRIMARY KEY,
  kind           TEXT NOT NULL,              -- channel, playlist or saved
  ext_id         TEXT NOT NULL,              -- YouTube's channel or playlist id
  title          TEXT NOT NULL,
  kids           INTEGER NOT NULL DEFAULT 0, -- children and guests may see it
  auto_download  INTEGER NOT NULL DEFAULT 0,
  quality        TEXT NOT NULL DEFAULT '1080',
  audio_only     INTEGER NOT NULL DEFAULT 0,
  subtitles      TEXT NOT NULL DEFAULT '',   -- languages such as en,de
  chapters       INTEGER NOT NULL DEFAULT 1,
  keep_last      INTEGER NOT NULL DEFAULT 0, -- 0 keeps everything
  delete_watched INTEGER NOT NULL DEFAULT 0,
  checked_at     INTEGER NOT NULL DEFAULT 0,
  last_error     TEXT NOT NULL DEFAULT '',
  UNIQUE (kind, ext_id)
) STRICT;

CREATE TABLE youtube_videos (
  id         INTEGER PRIMARY KEY,
  source_id  INTEGER NOT NULL REFERENCES youtube_sources(id) ON DELETE CASCADE,
  video_id   TEXT NOT NULL,
  title      TEXT NOT NULL,
  published  INTEGER NOT NULL,
  found_at   INTEGER NOT NULL,            -- 0 for videos there when the source was added
  keep       INTEGER NOT NULL DEFAULT 0,  -- rules leave it alone
  status     TEXT NOT NULL DEFAULT '',    -- '', queued, downloading, done, failed, trashed, removed
  error      TEXT NOT NULL DEFAULT '',
  attempts   INTEGER NOT NULL DEFAULT 0,
  retry_at   INTEGER NOT NULL DEFAULT 0,
  library_id INTEGER NOT NULL DEFAULT 0,
  root       TEXT NOT NULL DEFAULT '',
  rel        TEXT NOT NULL DEFAULT '',
  trashed_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE (source_id, video_id)
) STRICT;

CREATE TABLE youtube_watched (
  user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  video_id TEXT NOT NULL,
  PRIMARY KEY (user_id, video_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE youtube_seen (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  seen_at INTEGER NOT NULL
) STRICT;
