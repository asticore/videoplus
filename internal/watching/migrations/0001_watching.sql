CREATE TABLE watching_ratings (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  rating  INTEGER NOT NULL CHECK (rating BETWEEN 1 AND 10),
  PRIMARY KEY (user_id, item_id)
) STRICT, WITHOUT ROWID;

-- Parts of a file that can be skipped.
CREATE TABLE watching_markers (
  file_id  INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  kind     TEXT NOT NULL CHECK (kind IN ('intro','credits')),
  start_ms INTEGER NOT NULL,
  end_ms   INTEGER NOT NULL,          -- 0 and 0 means an admin removed it
  source   TEXT NOT NULL CHECK (source IN ('audio','manual')),
  PRIMARY KEY (file_id, kind)
) STRICT, WITHOUT ROWID;

-- Files whose sound has been compared, so it is done only once.
CREATE TABLE watching_analysed (
  file_id INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  size    INTEGER NOT NULL
) STRICT;

-- Smaller copies to take offline.
CREATE TABLE watching_copies (
  id         INTEGER PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  file_id    INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  height     INTEGER NOT NULL,
  status     TEXT NOT NULL CHECK (status IN ('queued','working','ready','failed')),
  progress   REAL NOT NULL DEFAULT 0,
  size       INTEGER NOT NULL DEFAULT 0,
  error      TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE (user_id, file_id, height)
) STRICT;

-- One row for each sitting. Every player saves progress, so history is made
-- from that and no player has to report anything more.
CREATE TABLE watching_plays (
  id         INTEGER PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  started_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  position   INTEGER NOT NULL,
  watched_ms INTEGER NOT NULL DEFAULT 0,
  completed  INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX watching_plays_user ON watching_plays(user_id, item_id, updated_at);
CREATE INDEX watching_plays_recent ON watching_plays(updated_at);

CREATE TRIGGER watching_play_new AFTER INSERT ON progress WHEN NEW.position > 0 BEGIN
  INSERT INTO watching_plays (user_id, item_id, started_at, updated_at, position, completed)
  VALUES (NEW.user_id, NEW.item_id, NEW.updated_at, NEW.updated_at, NEW.position, NEW.completed);
END;

CREATE TRIGGER watching_play_more AFTER UPDATE ON progress BEGIN
  UPDATE watching_plays SET
    watched_ms = watched_ms + CASE WHEN NEW.position > position AND NEW.position - position < 120000 THEN NEW.position - position ELSE 0 END,
    position = CASE WHEN NEW.position > 0 THEN NEW.position ELSE position END,
    completed = max(completed, NEW.completed),
    updated_at = NEW.updated_at
  WHERE id = (SELECT id FROM watching_plays WHERE user_id = NEW.user_id AND item_id = NEW.item_id
    AND updated_at > NEW.updated_at - 1800000 ORDER BY id DESC LIMIT 1);
  INSERT INTO watching_plays (user_id, item_id, started_at, updated_at, position, completed)
  SELECT NEW.user_id, NEW.item_id, NEW.updated_at, NEW.updated_at, NEW.position, NEW.completed
  WHERE NEW.position > 0 AND NOT EXISTS (SELECT 1 FROM watching_plays WHERE user_id = NEW.user_id AND item_id = NEW.item_id
    AND updated_at > NEW.updated_at - 1800000);
END;
