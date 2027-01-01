-- What a linked server may copy from here. No row means nothing.
CREATE TABLE network_shares (
  server_id TEXT PRIMARY KEY REFERENCES network_servers(id) ON DELETE CASCADE,
  libraries TEXT NOT NULL,     -- JSON list of library ids
  week_gb   INTEGER NOT NULL,  -- in any 7 days, 0 is no limit
  mbps      INTEGER NOT NULL   -- speed, 0 is no limit
) STRICT, WITHOUT ROWID;

-- What linked servers copied from here, kept for 30 days.
CREATE TABLE network_sent (
  id        INTEGER PRIMARY KEY,
  server_id TEXT NOT NULL REFERENCES network_servers(id) ON DELETE CASCADE,
  name      TEXT NOT NULL,
  bytes     INTEGER NOT NULL,
  at        INTEGER NOT NULL
) STRICT;
CREATE INDEX network_sent_recent ON network_sent(server_id, at);

-- Titles this server copies from linked servers.
CREATE TABLE network_copies (
  id         INTEGER PRIMARY KEY,
  server_id  TEXT NOT NULL REFERENCES network_servers(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL,           -- on that server
  title      TEXT NOT NULL,
  library_id INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
  root       TEXT NOT NULL DEFAULT '',   -- the folder it goes to, once chosen
  user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL, -- who asked
  status     TEXT NOT NULL CHECK (status IN ('asked','queued','copying','ready','failed')),
  files      TEXT NOT NULL DEFAULT '[]', -- JSON, once the other server listed them
  size       INTEGER NOT NULL DEFAULT 0,
  done       INTEGER NOT NULL DEFAULT 0, -- bytes
  error      TEXT NOT NULL DEFAULT '',
  retry_at   INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
) STRICT;
