-- One-time codes in join links. Only a hash is kept.
CREATE TABLE computers_links (
  code_hash  TEXT PRIMARY KEY,
  created_by INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

-- What the core nodes table does not have. nodes.token_hash holds the
-- fingerprint of the computer's public key.
CREATE TABLE computers_state (
  node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
  paused  INTEGER NOT NULL DEFAULT 0,
  changes INTEGER NOT NULL DEFAULT 0  -- its owner lets converted files be saved
) STRICT;
