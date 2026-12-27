-- What to do with the files of one library.
CREATE TABLE convert_rules (
  library_id INTEGER PRIMARY KEY REFERENCES libraries(id) ON DELETE CASCADE,
  rule       TEXT NOT NULL       -- JSON, see convert.Rule
) STRICT;

-- One file to convert or check. Finished rows are kept for undo and the totals.
CREATE TABLE convert_tasks (
  id            INTEGER PRIMARY KEY,
  kind          TEXT NOT NULL CHECK (kind IN ('convert','check')),
  -- queued, running, ready (checked, waiting to replace), done, kept (the new
  -- file was not good enough or not smaller), failed, undoing, undone
  status        TEXT NOT NULL,
  library_id    INTEGER REFERENCES libraries(id) ON DELETE SET NULL,
  file_id       INTEGER REFERENCES files(id) ON DELETE SET NULL,
  node_id       INTEGER NOT NULL,
  root          TEXT NOT NULL,
  rel           TEXT NOT NULL,       -- the original
  out_rel       TEXT NOT NULL DEFAULT '', -- the converted file at its final name
  old_rel       TEXT NOT NULL DEFAULT '', -- the original while it can be put back
  rule          TEXT NOT NULL,       -- JSON, as it was when queued
  rule_key      TEXT NOT NULL,
  size_before   INTEGER NOT NULL,
  modified      INTEGER NOT NULL,
  size_after    INTEGER NOT NULL DEFAULT 0,
  out_modified  INTEGER NOT NULL DEFAULT 0,
  score         REAL,                -- how alike the pictures are, 0 to 1
  worker_id     INTEGER,
  progress      REAL NOT NULL DEFAULT 0,
  note          TEXT NOT NULL DEFAULT '', -- one sentence for the person
  attempts      INTEGER NOT NULL DEFAULT 0,
  run_at        INTEGER NOT NULL,
  created_at    INTEGER NOT NULL,
  started_at    INTEGER,
  finished_at   INTEGER
) STRICT;
CREATE INDEX convert_tasks_due ON convert_tasks(status, run_at);
CREATE INDEX convert_tasks_file ON convert_tasks(file_id);
CREATE INDEX convert_tasks_place ON convert_tasks(node_id, root, rel);
CREATE UNIQUE INDEX convert_tasks_once ON convert_tasks(kind, node_id, root, rel) WHERE status IN ('queued','running','ready','undoing');

-- The last health check of each file.
CREATE TABLE convert_health (
  file_id    INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  size       INTEGER NOT NULL,
  modified   INTEGER NOT NULL,
  thorough   INTEGER NOT NULL,
  problem    TEXT NOT NULL,       -- "" when the file is fine
  checked_at INTEGER NOT NULL,
  requested_at INTEGER            -- when a replacement was asked for
) STRICT;

-- Files already sent to Tdarr.
CREATE TABLE convert_sent (
  file_id  INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  modified INTEGER NOT NULL
) STRICT;
