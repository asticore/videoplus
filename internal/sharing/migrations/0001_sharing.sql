CREATE TABLE sharing_invites (
  id            INTEGER PRIMARY KEY,
  token         TEXT NOT NULL UNIQUE,   -- kept so the link can be shown again
  role          TEXT NOT NULL,
  all_libraries INTEGER NOT NULL,
  libraries     TEXT NOT NULL,          -- JSON list of ids
  uses_left     INTEGER NOT NULL,
  expires_at    INTEGER NOT NULL,
  created_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE sharing_links (
  id         INTEGER PRIMARY KEY,
  token      TEXT NOT NULL UNIQUE,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  password   TEXT NOT NULL,             -- hash, or '' for none
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL
) STRICT;
