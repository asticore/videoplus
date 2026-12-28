-- The server's own key pair, which push services use to recognise it.
CREATE TABLE push_keys (
  id      INTEGER PRIMARY KEY CHECK (id = 1),
  private BLOB NOT NULL
) STRICT;

-- One browser that asked for notifications. It goes when its session does, so
-- signing out or changing a password stops them.
CREATE TABLE push_subscriptions (
  session_id INTEGER PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
  endpoint   TEXT NOT NULL UNIQUE,
  p256dh     TEXT NOT NULL,
  auth       TEXT NOT NULL,
  new_titles INTEGER NOT NULL,
  problems   INTEGER NOT NULL,
  created_at INTEGER NOT NULL
) STRICT;

-- The newest item already announced in each library.
CREATE TABLE push_seen (
  library_id INTEGER PRIMARY KEY REFERENCES libraries(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL
) STRICT;
