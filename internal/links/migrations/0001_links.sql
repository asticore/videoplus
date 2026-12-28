-- One row: what the admin set up, as JSON.
CREATE TABLE links_settings (
  id   INTEGER PRIMARY KEY CHECK (id = 1),
  data TEXT NOT NULL
) STRICT;

-- A person's own account on another platform.
CREATE TABLE links_accounts (
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  service    TEXT NOT NULL,              -- trakt or lastfm
  token      TEXT NOT NULL,
  refresh    TEXT NOT NULL DEFAULT '',
  expires_at INTEGER NOT NULL DEFAULT 0, -- 0 never
  cursor     INTEGER NOT NULL,           -- everything played up to here was sent
  error      TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (user_id, service)
) STRICT, WITHOUT ROWID;
