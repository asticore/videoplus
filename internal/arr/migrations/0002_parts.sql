-- A unit such as an album is a set of files. rel is then the first of them, and
-- parts holds all of them as JSON, see Part.
ALTER TABLE arr_files ADD COLUMN parts TEXT NOT NULL DEFAULT '[]';
