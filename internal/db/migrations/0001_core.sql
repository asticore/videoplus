-- Times are Unix milliseconds. Durations and positions are milliseconds.

CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL            -- JSON
) STRICT;

CREATE TABLE modules (
  id      TEXT PRIMARY KEY,
  enabled INTEGER NOT NULL
) STRICT;

CREATE TABLE users (
  id            INTEGER PRIMARY KEY,
  name          TEXT NOT NULL UNIQUE COLLATE NOCASE,
  password_hash TEXT NOT NULL,
  role          TEXT NOT NULL CHECK (role IN ('admin','member','child','guest')),
  all_libraries INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE sessions (
  id           INTEGER PRIMARY KEY,
  token_hash   TEXT NOT NULL UNIQUE,
  user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  device       TEXT NOT NULL,
  created_at   INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  expires_at   INTEGER NOT NULL
) STRICT;
CREATE INDEX sessions_user ON sessions(user_id);

CREATE TABLE api_keys (
  id           INTEGER PRIMARY KEY,
  key_hash     TEXT NOT NULL UNIQUE,
  user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name         TEXT NOT NULL,
  created_at   INTEGER NOT NULL,
  last_used_at INTEGER
) STRICT;

CREATE TABLE webhooks (
  id         INTEGER PRIMARY KEY,
  url        TEXT NOT NULL,
  secret     TEXT NOT NULL,
  events     TEXT NOT NULL,      -- JSON list, empty means every event
  created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE jobs (
  id          INTEGER PRIMARY KEY,
  kind        TEXT NOT NULL,
  dedupe_key  TEXT NOT NULL DEFAULT '',
  payload     TEXT NOT NULL,     -- JSON
  status      TEXT NOT NULL CHECK (status IN ('queued','running','done','failed')),
  attempts    INTEGER NOT NULL DEFAULT 0,
  progress    REAL NOT NULL DEFAULT 0,
  message     TEXT NOT NULL DEFAULT '',
  error       TEXT NOT NULL DEFAULT '',
  run_at      INTEGER NOT NULL,
  created_at  INTEGER NOT NULL,
  finished_at INTEGER
) STRICT;
CREATE INDEX jobs_due ON jobs(status, run_at);
CREATE UNIQUE INDEX jobs_dedupe ON jobs(kind, dedupe_key) WHERE status = 'queued' AND dedupe_key <> '';

-- A node is a computer that belongs to this Video Plus. Node 1 is the main
-- host. Others connect to it, to share their folders or to convert files.
CREATE TABLE nodes (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL,
  owner_id     INTEGER REFERENCES users(id) ON DELETE SET NULL,
  token_hash   TEXT UNIQUE,      -- null for the main host
  storage      INTEGER NOT NULL DEFAULT 0, -- shares folders
  worker       INTEGER NOT NULL DEFAULT 0, -- converts files
  platform     TEXT NOT NULL DEFAULT '',
  version      TEXT NOT NULL DEFAULT '',
  created_at   INTEGER NOT NULL,
  last_seen_at INTEGER
) STRICT;
INSERT INTO nodes (id, name, storage, worker, created_at) VALUES (1, 'Main server', 1, 1, 0);

-- Shared library model. Every media type uses these tables.

CREATE TABLE libraries (
  id              INTEGER PRIMARY KEY,
  name            TEXT NOT NULL,
  kind            TEXT NOT NULL, -- movies, tv, and whatever modules register
  created_at      INTEGER NOT NULL,
  last_scanned_at INTEGER,
  last_error      TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE library_paths (
  library_id INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
  node_id    INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  path       TEXT NOT NULL,      -- in the node's own style, such as D:\Movies
  PRIMARY KEY (library_id, node_id, path)
) STRICT, WITHOUT ROWID;

CREATE TABLE user_libraries (
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  library_id INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, library_id)
) STRICT, WITHOUT ROWID;

-- An item is anything a person browses: a movie, a show, a season, an episode,
-- later an album, a book, a photo or a game. parent_id builds the tree.
CREATE TABLE items (
  id          INTEGER PRIMARY KEY,
  library_id  INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
  parent_id   INTEGER REFERENCES items(id) ON DELETE CASCADE,
  type        TEXT NOT NULL,
  key         TEXT NOT NULL,     -- stable identity inside the library
  title       TEXT NOT NULL,
  sort_title  TEXT NOT NULL,
  year        INTEGER NOT NULL DEFAULT 0,
  season      INTEGER,
  number      INTEGER,
  released    TEXT NOT NULL DEFAULT '',  -- YYYY-MM-DD
  overview    TEXT NOT NULL DEFAULT '',
  rating      TEXT NOT NULL DEFAULT '',  -- age rating, such as PG-13
  duration_ms INTEGER NOT NULL DEFAULT 0,
  playable    INTEGER NOT NULL DEFAULT 0,
  available   INTEGER NOT NULL DEFAULT 0, -- it or a descendant has a file on disk
  extra       TEXT NOT NULL DEFAULT '{}', -- JSON for fields only one module needs
  added_at    INTEGER NOT NULL,
  UNIQUE (library_id, key)
) STRICT;
CREATE INDEX items_parent ON items(parent_id, season, number);
CREATE INDEX items_browse ON items(library_id, type, available, sort_title);
CREATE INDEX items_recent ON items(playable, available, added_at);

CREATE TABLE item_external_ids (
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  source  TEXT NOT NULL,         -- tmdb, tvdb, imdb, musicbrainz
  value   TEXT NOT NULL,
  PRIMARY KEY (item_id, source)
) STRICT, WITHOUT ROWID;
CREATE INDEX item_external_lookup ON item_external_ids(source, value);

CREATE TABLE item_images (
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  kind    TEXT NOT NULL,         -- poster, backdrop
  node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  root    TEXT NOT NULL,
  rel     TEXT NOT NULL,
  PRIMARY KEY (item_id, kind)
) STRICT, WITHOUT ROWID;

-- A file is found by node, library folder and the path below that folder, which
-- always uses forward slashes whatever system the node runs.
CREATE TABLE files (
  id          INTEGER PRIMARY KEY,
  library_id  INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
  node_id     INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  root        TEXT NOT NULL,
  rel         TEXT NOT NULL,
  size        INTEGER NOT NULL,
  modified_at INTEGER NOT NULL,
  probed      INTEGER NOT NULL DEFAULT 0,
  probe       TEXT NOT NULL DEFAULT '{}', -- JSON, see media.Probe
  missing_at  INTEGER,
  added_at    INTEGER NOT NULL,
  UNIQUE (library_id, node_id, root, rel)
) STRICT;

-- Many to many: one file can hold two episodes, one movie can have two versions.
CREATE TABLE item_files (
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  PRIMARY KEY (item_id, file_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX item_files_file ON item_files(file_id);

-- Watch, listen or read progress. position is milliseconds, or a page for books.
CREATE TABLE progress (
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL DEFAULT 0,
  length     INTEGER NOT NULL DEFAULT 0,
  completed  INTEGER NOT NULL DEFAULT 0,
  plays      INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, item_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX progress_recent ON progress(user_id, updated_at);

CREATE TABLE people (
  id   INTEGER PRIMARY KEY,
  name TEXT NOT NULL
) STRICT;

CREATE TABLE item_people (
  item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  person_id INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  role      TEXT NOT NULL,       -- actor, director, author, artist
  character TEXT NOT NULL DEFAULT '',
  position  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (item_id, person_id, role)
) STRICT, WITHOUT ROWID;
CREATE INDEX item_people_person ON item_people(person_id);

CREATE TABLE item_tags (
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  kind    TEXT NOT NULL,         -- genre, tag, studio
  value   TEXT NOT NULL COLLATE NOCASE,
  PRIMARY KEY (item_id, kind, value)
) STRICT, WITHOUT ROWID;
CREATE INDEX item_tags_value ON item_tags(kind, value);

-- owner_id is null for shared collections and set for personal playlists.
CREATE TABLE collections (
  id         INTEGER PRIMARY KEY,
  owner_id   INTEGER REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  kind       TEXT NOT NULL,      -- collection, playlist
  created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE collection_items (
  collection_id INTEGER NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
  item_id       INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  position      INTEGER NOT NULL,
  PRIMARY KEY (collection_id, item_id)
) STRICT, WITHOUT ROWID;
