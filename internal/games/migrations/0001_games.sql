CREATE TABLE games_state (
  item_id    INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
  status     TEXT NOT NULL, -- matched, unmatched or manual
  checked_at INTEGER NOT NULL
);
CREATE TABLE games_saves (
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL, -- state or sram
  data       BLOB NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, item_id, kind)
);
CREATE TABLE games_steam (
  user_id  INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  api_key  TEXT NOT NULL,
  steam_id TEXT NOT NULL,
  synced_at INTEGER
);
CREATE TABLE games_owned (
  user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  source   TEXT NOT NULL, -- steam, or import for a list the person gave
  store    TEXT NOT NULL, -- steam, gog, epic or other
  store_id TEXT NOT NULL,
  title    TEXT NOT NULL,
  minutes  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, source, store, store_id)
);
