-- What was tried for each album, so nothing is looked up again and again.
CREATE TABLE music_matches (
  item_id  INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
  state    TEXT NOT NULL CHECK (state IN ('found', 'none', 'manual')),
  tried_at INTEGER NOT NULL,
  cover_at INTEGER NOT NULL DEFAULT 0     -- when a cover was last looked for
) STRICT;

-- Lyrics found online. Empty text means that there are none.
CREATE TABLE music_lyrics (
  item_id    INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
  synced     TEXT NOT NULL,
  plain      TEXT NOT NULL,
  fetched_at INTEGER NOT NULL
) STRICT;
