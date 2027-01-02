-- Audio tracks that were added, so each one can be undone.
CREATE TABLE dubbing_changes (
  id       INTEGER PRIMARY KEY,
  file_id  INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
  node_id  INTEGER NOT NULL,
  root     TEXT NOT NULL,
  rel      TEXT NOT NULL,             -- the video that was replaced, or the new file beside it
  original TEXT NOT NULL DEFAULT '',  -- where the replaced video is kept, "" when nothing was replaced
  beside   INTEGER NOT NULL,
  language TEXT NOT NULL,
  added_at INTEGER NOT NULL
) STRICT;

-- Dubs that ElevenLabs is making. Kept so that a restart does not pay twice.
CREATE TABLE dubbing_jobs (
  file_id    INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
  language   TEXT NOT NULL,
  dubbing_id TEXT NOT NULL,
  PRIMARY KEY (file_id, language)
) STRICT;
