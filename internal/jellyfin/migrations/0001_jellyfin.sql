CREATE TABLE jellyfin_favorites (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, item_id)
) STRICT, WITHOUT ROWID;

-- What an app remembers about its own screens, such as the home page order.
CREATE TABLE jellyfin_prefs (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  client  TEXT NOT NULL,
  id      TEXT NOT NULL,
  value   TEXT NOT NULL,          -- JSON
  PRIMARY KEY (user_id, client, id)
) STRICT, WITHOUT ROWID;

-- API keys made by signing in with a code, so that signing out deletes them.
CREATE TABLE jellyfin_keys (
  token_hash TEXT PRIMARY KEY,
  key_id     INTEGER NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
