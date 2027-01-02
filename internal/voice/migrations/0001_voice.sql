-- One voice key for each account. Only its hash is kept.
CREATE TABLE voice_keys (
  user_id  INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  key_hash TEXT NOT NULL UNIQUE
) STRICT;
