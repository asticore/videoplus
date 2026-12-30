-- The accounts that follow a person between servers. doc is signed with the
-- account's own key. A row without a user is kept, so a deletion still spreads.
CREATE TABLE network_profiles (
  id      TEXT PRIMARY KEY,
  user_id INTEGER UNIQUE REFERENCES users(id) ON DELETE SET NULL,
  doc     TEXT NOT NULL
) STRICT, WITHOUT ROWID;

-- Other servers. record is signed by that server. linked means that an admin
-- here and an admin there agreed to work together.
CREATE TABLE network_servers (
  id     TEXT PRIMARY KEY,
  record TEXT NOT NULL,
  linked INTEGER NOT NULL DEFAULT 0
) STRICT, WITHOUT ROWID;

-- Unused access files and link files.
CREATE TABLE network_passes (
  code_hash     TEXT PRIMARY KEY,
  kind          TEXT NOT NULL,
  role          TEXT NOT NULL,
  all_libraries INTEGER NOT NULL,
  libraries     TEXT NOT NULL,
  expires_at    INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

-- Access that a linked server offers to someone here.
CREATE TABLE network_offers (
  user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  server_id TEXT NOT NULL,
  pass      TEXT NOT NULL,
  PRIMARY KEY (user_id, server_id)
) STRICT, WITHOUT ROWID;

-- How far each server's watch history has been read.
CREATE TABLE network_read (
  profile_id TEXT NOT NULL,
  server_id  TEXT NOT NULL,
  since      INTEGER NOT NULL,
  PRIMARY KEY (profile_id, server_id)
) STRICT, WITHOUT ROWID;

-- History from other servers, kept for titles that are not here yet.
CREATE TABLE network_history (
  profile_id TEXT NOT NULL,
  key        TEXT NOT NULL,
  keys       TEXT NOT NULL,
  position   INTEGER NOT NULL,
  length     INTEGER NOT NULL,
  completed  INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (profile_id, key)
) STRICT, WITHOUT ROWID;
