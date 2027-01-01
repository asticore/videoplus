-- The tags of files as they were before Video Plus first wrote to them, so that
-- they can be put back. JSON: for each field the tags as they stood in the file.
CREATE TABLE music_old_tags (
  file_id    INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  tags       TEXT NOT NULL,
  changed_at INTEGER NOT NULL
) STRICT;
