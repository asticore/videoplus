-- Titles that are followed: movies and shows, and whatever other modules add.
CREATE TABLE arr_titles (
  id           INTEGER PRIMARY KEY,
  kind         TEXT NOT NULL,             -- the library kind, such as movies
  library_id   INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
  root         TEXT NOT NULL,             -- library folder on the main server
  path         TEXT NOT NULL,             -- its own folder below root, '' if none
  title        TEXT NOT NULL,
  sort_title   TEXT NOT NULL,
  year         INTEGER NOT NULL DEFAULT 0,
  series       TEXT NOT NULL DEFAULT 'standard', -- standard, daily or anime
  monitored    INTEGER NOT NULL DEFAULT 1,
  monitor_new  INTEGER NOT NULL DEFAULT 1, -- follow units that appear later
  profile_id   INTEGER NOT NULL DEFAULT 0,
  tags         TEXT NOT NULL DEFAULT '[]',
  info         TEXT NOT NULL DEFAULT '{}', -- JSON, see Info
  added_at     INTEGER NOT NULL,
  refreshed_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX arr_titles_kind ON arr_titles(kind, sort_title);
CREATE INDEX arr_titles_library ON arr_titles(library_id);

CREATE TABLE arr_title_ids (
  title_id INTEGER NOT NULL REFERENCES arr_titles(id) ON DELETE CASCADE,
  kind     TEXT NOT NULL,
  source   TEXT NOT NULL,                 -- tmdb, tvdb, imdb, tvmaze
  value    TEXT NOT NULL,
  PRIMARY KEY (title_id, source)
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX arr_title_ids_value ON arr_title_ids(kind, source, value);

-- One file of a title, with what is known about the release it came from.
CREATE TABLE arr_files (
  id        INTEGER PRIMARY KEY,
  title_id  INTEGER NOT NULL REFERENCES arr_titles(id) ON DELETE CASCADE,
  node_id   INTEGER NOT NULL DEFAULT 1,
  root      TEXT NOT NULL,
  rel       TEXT NOT NULL,
  size      INTEGER NOT NULL,
  quality   TEXT NOT NULL,
  revision  INTEGER NOT NULL DEFAULT 1,
  languages TEXT NOT NULL DEFAULT '[]',
  grp       TEXT NOT NULL DEFAULT '',
  edition   TEXT NOT NULL DEFAULT '',
  scene     TEXT NOT NULL DEFAULT '',     -- release name
  hash      TEXT NOT NULL DEFAULT '',     -- id of the release, to not take it again
  media     TEXT NOT NULL DEFAULT '{}',   -- JSON, see Media
  added_at  INTEGER NOT NULL,
  UNIQUE (node_id, root, rel)
) STRICT;
CREATE INDEX arr_files_title ON arr_files(title_id);

-- What a title is made of: the movie itself, episodes, albums.
CREATE TABLE arr_units (
  id        INTEGER PRIMARY KEY,
  title_id  INTEGER NOT NULL REFERENCES arr_titles(id) ON DELETE CASCADE,
  season    INTEGER NOT NULL DEFAULT 0,
  number    INTEGER NOT NULL DEFAULT 0,
  absolute  INTEGER NOT NULL DEFAULT 0,
  title     TEXT NOT NULL DEFAULT '',
  released  TEXT NOT NULL DEFAULT '',     -- YYYY-MM-DD
  runtime   INTEGER NOT NULL DEFAULT 0,   -- minutes
  overview  TEXT NOT NULL DEFAULT '',
  extra     TEXT NOT NULL DEFAULT '{}',
  monitored INTEGER NOT NULL DEFAULT 1,
  file_id   INTEGER REFERENCES arr_files(id) ON DELETE SET NULL,
  searched_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE (title_id, season, number)
) STRICT;
CREATE INDEX arr_units_released ON arr_units(released);
CREATE INDEX arr_units_file ON arr_units(file_id);

-- Indexers, download programs, profiles, formats and the other lists an admin
-- manages. Each is one JSON document.
CREATE TABLE arr_config (
  id   INTEGER PRIMARY KEY AUTOINCREMENT,
  type TEXT NOT NULL,
  data TEXT NOT NULL
) STRICT;
CREATE INDEX arr_config_type ON arr_config(type);

CREATE TABLE arr_indexer_state (
  indexer_id INTEGER PRIMARY KEY REFERENCES arr_config(id) ON DELETE CASCADE,
  caps       TEXT NOT NULL DEFAULT '',
  caps_at    INTEGER NOT NULL DEFAULT 0,
  failures   INTEGER NOT NULL DEFAULT 0,
  until      INTEGER NOT NULL DEFAULT 0,  -- left alone until then
  error      TEXT NOT NULL DEFAULT '',
  newest     TEXT NOT NULL DEFAULT ''     -- guid of the newest release seen
) STRICT;

CREATE TABLE arr_indexer_log (
  id         INTEGER PRIMARY KEY,
  indexer_id INTEGER NOT NULL REFERENCES arr_config(id) ON DELETE CASCADE,
  at         INTEGER NOT NULL,
  action     TEXT NOT NULL,               -- search, rss or grab
  ok         INTEGER NOT NULL,
  ms         INTEGER NOT NULL,
  results    INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX arr_indexer_log_at ON arr_indexer_log(indexer_id, at);

-- The queue.
CREATE TABLE arr_grabs (
  id          INTEGER PRIMARY KEY,
  title_id    INTEGER REFERENCES arr_titles(id) ON DELETE SET NULL,
  units       TEXT NOT NULL,              -- JSON list of unit ids
  client_id   INTEGER NOT NULL,
  download_id TEXT NOT NULL,
  release     TEXT NOT NULL,              -- JSON, see Pick
  state       TEXT NOT NULL,
  message     TEXT NOT NULL DEFAULT '',
  size        INTEGER NOT NULL DEFAULT 0,
  remaining   INTEGER NOT NULL DEFAULT 0,
  eta         INTEGER NOT NULL DEFAULT 0,
  path        TEXT NOT NULL DEFAULT '',
  added_at    INTEGER NOT NULL,
  changed_at  INTEGER NOT NULL,           -- when it last made progress
  strikes     INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX arr_grabs_state ON arr_grabs(state);

-- Releases that wait, because a better one may still come.
CREATE TABLE arr_pending (
  id       INTEGER PRIMARY KEY,
  title_id INTEGER NOT NULL REFERENCES arr_titles(id) ON DELETE CASCADE,
  units    TEXT NOT NULL,
  release  TEXT NOT NULL,
  until    INTEGER NOT NULL,
  added_at INTEGER NOT NULL
) STRICT;

CREATE TABLE arr_history (
  id       INTEGER PRIMARY KEY,
  at       INTEGER NOT NULL,
  event    TEXT NOT NULL,                 -- grabbed, imported, failed, deleted, renamed
  title_id INTEGER,
  units    TEXT NOT NULL DEFAULT '[]',
  title    TEXT NOT NULL,                 -- as it was called then
  name     TEXT NOT NULL,                 -- release or file name
  data     TEXT NOT NULL DEFAULT '{}'
) STRICT;
CREATE INDEX arr_history_at ON arr_history(at);
CREATE INDEX arr_history_title ON arr_history(title_id);

CREATE TABLE arr_blocklist (
  id       INTEGER PRIMARY KEY,
  title_id INTEGER REFERENCES arr_titles(id) ON DELETE CASCADE,
  name     TEXT NOT NULL,
  hash     TEXT NOT NULL,                 -- info hash, or source and guid
  indexer  TEXT NOT NULL DEFAULT '',
  reason   TEXT NOT NULL,
  at       INTEGER NOT NULL
) STRICT;
CREATE INDEX arr_blocklist_title ON arr_blocklist(title_id);

-- Replaced and deleted files, until they are removed for good.
CREATE TABLE arr_recycled (
  id       INTEGER PRIMARY KEY,
  root     TEXT NOT NULL,
  rel      TEXT NOT NULL,                 -- where it was
  kept     TEXT NOT NULL,                 -- where it is now, below root
  size     INTEGER NOT NULL,
  title    TEXT NOT NULL,
  reason   TEXT NOT NULL,
  file     TEXT NOT NULL DEFAULT '',      -- JSON of the File row, to restore it
  units    TEXT NOT NULL DEFAULT '[]',
  at       INTEGER NOT NULL
) STRICT;

-- Every file a sort or rename moved, so it can be undone.
CREATE TABLE arr_moves (
  id        INTEGER PRIMARY KEY,
  batch     INTEGER NOT NULL,             -- the time it started
  source    TEXT NOT NULL,
  target    TEXT NOT NULL,
  how       TEXT NOT NULL,                -- move, copy or hardlink
  undone_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX arr_moves_batch ON arr_moves(batch);
