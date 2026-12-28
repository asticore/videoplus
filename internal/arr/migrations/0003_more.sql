-- Titles an import list may not add again, because they were deleted here.
CREATE TABLE arr_excluded (
  kind   TEXT NOT NULL,
  source TEXT NOT NULL,
  value  TEXT NOT NULL,
  title  TEXT NOT NULL,
  at     INTEGER NOT NULL,
  PRIMARY KEY (kind, source, value)
) STRICT, WITHOUT ROWID;

CREATE TABLE arr_requests (
  id         INTEGER PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL,
  ids        TEXT NOT NULL,               -- JSON
  info       TEXT NOT NULL,               -- JSON, see Info
  seasons    TEXT NOT NULL DEFAULT '[]',  -- JSON. Empty means everything
  status     TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'declined')),
  answer     TEXT NOT NULL DEFAULT '',
  title_id   INTEGER REFERENCES arr_titles(id) ON DELETE SET NULL,
  created_at INTEGER NOT NULL,
  answered_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX arr_requests_user ON arr_requests(user_id, created_at);

-- Limits for one person, in place of the general ones.
CREATE TABLE arr_request_limits (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  data    TEXT NOT NULL                   -- JSON, see RequestLimit
) STRICT;

-- Titles a cleanup rule wants to delete, shown for a while first.
CREATE TABLE arr_leaving (
  title_id INTEGER NOT NULL REFERENCES arr_titles(id) ON DELETE CASCADE,
  rule_id  INTEGER NOT NULL REFERENCES arr_config(id) ON DELETE CASCADE,
  since    INTEGER NOT NULL,
  keep     INTEGER NOT NULL DEFAULT 0,    -- a person said no
  PRIMARY KEY (title_id, rule_id)
) STRICT, WITHOUT ROWID;

-- Subtitles that were downloaded.
CREATE TABLE arr_subtitles (
  id        INTEGER PRIMARY KEY,
  file_id   INTEGER NOT NULL REFERENCES arr_files(id) ON DELETE CASCADE,
  language  TEXT NOT NULL,
  provider  TEXT NOT NULL,
  ref       TEXT NOT NULL,                -- the provider's id
  name      TEXT NOT NULL,
  score     INTEGER NOT NULL,
  path      TEXT NOT NULL,                -- below the root of the file
  shift_ms  INTEGER NOT NULL DEFAULT 0,
  at        INTEGER NOT NULL,
  UNIQUE (file_id, language)
) STRICT;
CREATE TABLE arr_subtitle_tries (
  file_id  INTEGER NOT NULL REFERENCES arr_files(id) ON DELETE CASCADE,
  language TEXT NOT NULL,
  at       INTEGER NOT NULL,
  PRIMARY KEY (file_id, language)
) STRICT, WITHOUT ROWID;

-- Ratings people gave in Plex or Jellyfin, from 0 to 10.
CREATE TABLE arr_ratings (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  rating  REAL NOT NULL,
  PRIMARY KEY (user_id, item_id)
) STRICT, WITHOUT ROWID;
