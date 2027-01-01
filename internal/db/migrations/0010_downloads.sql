-- What people took away to keep, for limits that count the last 7 days. Asking
-- for the same file again within a day, as a resumed download does, is one row.
CREATE TABLE downloads (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  key     TEXT NOT NULL,     -- such as file:12
  bytes   INTEGER NOT NULL,
  at      INTEGER NOT NULL,
  PRIMARY KEY (user_id, key, at)
) STRICT, WITHOUT ROWID;
