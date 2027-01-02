-- Titles whose place changed here and is not queued for the other servers yet.
CREATE TABLE network_changed (
  user_id INTEGER NOT NULL,
  item_id INTEGER NOT NULL,
  PRIMARY KEY (user_id, item_id)
) STRICT, WITHOUT ROWID;

CREATE TRIGGER network_progress_new AFTER INSERT ON progress
WHEN EXISTS (SELECT 1 FROM network_profiles WHERE user_id = NEW.user_id) BEGIN
  -- Not OR IGNORE: the conflict rule of the outer statement replaces it here.
  INSERT INTO network_changed (user_id, item_id) SELECT NEW.user_id, NEW.item_id
  WHERE NOT EXISTS (SELECT 1 FROM network_changed WHERE user_id = NEW.user_id AND item_id = NEW.item_id);
END;

CREATE TRIGGER network_progress_more AFTER UPDATE ON progress
WHEN EXISTS (SELECT 1 FROM network_profiles WHERE user_id = NEW.user_id) BEGIN
  -- Not OR IGNORE: the conflict rule of the outer statement replaces it here.
  INSERT INTO network_changed (user_id, item_id) SELECT NEW.user_id, NEW.item_id
  WHERE NOT EXISTS (SELECT 1 FROM network_changed WHERE user_id = NEW.user_id AND item_id = NEW.item_id);
END;

-- History another server has not taken yet. It does not belong to the account
-- here, so it is still sent after the account is removed.
CREATE TABLE network_outbox (
  profile_id TEXT NOT NULL,
  server_id  TEXT NOT NULL,
  key        TEXT NOT NULL,
  keys       TEXT NOT NULL,
  position   INTEGER NOT NULL,
  length     INTEGER NOT NULL,
  completed  INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  queued_at  INTEGER NOT NULL,
  PRIMARY KEY (profile_id, server_id, key)
) STRICT, WITHOUT ROWID;
