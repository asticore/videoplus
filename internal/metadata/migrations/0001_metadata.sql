-- What the last lookup found for each movie, show, season and episode.
CREATE TABLE metadata_state (
  item_id    INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
  status     TEXT NOT NULL CHECK (status IN ('matched','unmatched','manual')),
  provider   TEXT NOT NULL DEFAULT '',  -- tmdb, tvdb
  ref        TEXT NOT NULL DEFAULT '',  -- the provider's id for a movie or show
  own_text   INTEGER NOT NULL DEFAULT 0, -- it had a description from an NFO first
  checked_at INTEGER NOT NULL
) STRICT;
