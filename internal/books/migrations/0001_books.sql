-- What was read from inside each book. stamp says which files it came from.
CREATE TABLE books_meta (
  item_id  INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
  stamp    TEXT NOT NULL,
  author   TEXT NOT NULL DEFAULT '',
  series   TEXT NOT NULL DEFAULT '',
  number   REAL NOT NULL DEFAULT 0,
  rtl      INTEGER NOT NULL DEFAULT 0, -- pages turn right to left, as in manga
  ko_hash  TEXT NOT NULL DEFAULT '',   -- how KOReader names the file
  ko_name  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX books_meta_ko ON books_meta(ko_hash);
CREATE INDEX books_meta_name ON books_meta(ko_name);

CREATE TABLE books_progress (
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  -- part is the chapter, page or audio file, from 0. offset is how far into it:
  -- a fraction for a chapter, seconds for audio.
  part       INTEGER NOT NULL DEFAULT 0,
  offset     REAL NOT NULL DEFAULT 0,
  percent    REAL NOT NULL DEFAULT 0, -- 0 to 1
  completed  INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, item_id)
);

-- A person's choices: how one book turns, and where to send books.
CREATE TABLE books_direction (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  rtl     INTEGER NOT NULL,
  PRIMARY KEY (user_id, item_id)
);
CREATE TABLE books_devices (
  user_id  INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  email    TEXT NOT NULL DEFAULT '',
  ko_key   TEXT NOT NULL DEFAULT '' -- hash of what KOReader sends
);

-- Positions as KOReader sent them, also for books this server does not have.
CREATE TABLE books_koreader (
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  document   TEXT NOT NULL,
  progress   TEXT NOT NULL,
  percentage REAL NOT NULL,
  device     TEXT NOT NULL,
  device_id  TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, document)
);
