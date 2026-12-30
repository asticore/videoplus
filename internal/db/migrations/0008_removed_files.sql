-- Duplicates a person removed. The file keeps a hidden name beside where it was
-- until it is restored or deleted for good.
CREATE TABLE removed_files (
  file_id INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  hidden  TEXT NOT NULL,   -- where it is now, below the file's root
  title   TEXT NOT NULL,
  at      INTEGER NOT NULL
) STRICT;
