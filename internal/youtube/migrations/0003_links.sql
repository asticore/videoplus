-- One-off downloads of a pasted link from any site. Private ones go to an adult
-- library and are listed only while that area is unlocked.
CREATE TABLE youtube_links (
  id         INTEGER PRIMARY KEY,
  url        TEXT NOT NULL,
  private    INTEGER NOT NULL,
  library_id INTEGER NOT NULL,
  root       TEXT NOT NULL,
  title      TEXT NOT NULL DEFAULT '',
  files      INTEGER NOT NULL DEFAULT 0,
  status     TEXT NOT NULL DEFAULT 'queued', -- queued, downloading, done, failed
  error      TEXT NOT NULL DEFAULT '',
  added_at   INTEGER NOT NULL
) STRICT;
