-- One row for each photo or video, next to its row in items. taken_at is the
-- time on the camera's clock, stored as if it were UTC, so a photo stays on the
-- day it was taken whatever time zone it is viewed in.
CREATE TABLE photos_items (
  item_id      INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
  file_id      INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE, -- the one to show
  motion_id    INTEGER REFERENCES files(id) ON DELETE SET NULL,         -- the video of a Live Photo
  sig          TEXT NOT NULL,              -- size and time of the files that were read
  state        INTEGER NOT NULL DEFAULT 0, -- 0 waiting, 1 read, 2 no picture could be made
  taken_at     INTEGER NOT NULL,
  dated        INTEGER NOT NULL DEFAULT 0, -- 1 when the date is better than the file's own
  width        INTEGER NOT NULL DEFAULT 0, -- the right way up
  height       INTEGER NOT NULL DEFAULT 0,
  video        INTEGER NOT NULL DEFAULT 0,
  raw          INTEGER NOT NULL DEFAULT 0,
  duration_ms  INTEGER NOT NULL DEFAULT 0,
  motion_at    INTEGER NOT NULL DEFAULT 0, -- where a video starts inside the photo file, or 0
  lat          REAL,
  lon          REAL,
  country      TEXT NOT NULL DEFAULT '',   -- two letters
  city         TEXT NOT NULL DEFAULT '',
  camera       TEXT NOT NULL DEFAULT '',
  exif         TEXT NOT NULL DEFAULT '{}', -- JSON, see Exif
  description  TEXT NOT NULL DEFAULT '',
  color        INTEGER NOT NULL DEFAULT 0, -- shown while the picture loads
  dhash        INTEGER,                    -- similar pictures have similar bits
  sha256       TEXT NOT NULL DEFAULT '',   -- only for files that share their size with another
  ai           INTEGER NOT NULL DEFAULT 0, -- version of the AI that looked at it
  words        TEXT NOT NULL DEFAULT '',   -- text found in the photo
  fixed_taken  INTEGER,                    -- what a person entered, which always wins
  fixed_lat    REAL,
  fixed_lon    REAL,
  trashed_at   INTEGER
) STRICT;
CREATE INDEX photos_taken ON photos_items(taken_at);
CREATE INDEX photos_place ON photos_items(country, city);
CREATE INDEX photos_geo ON photos_items(lat, lon) WHERE lat IS NOT NULL;
CREATE INDEX photos_waiting ON photos_items(state, ai);
CREATE INDEX photos_file ON photos_items(file_id);

CREATE TABLE photos_favorites (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, item_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE photos_albums (
  id         INTEGER PRIMARY KEY,
  owner_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  rule       TEXT NOT NULL DEFAULT '',     -- JSON filter of an automatic album
  cover_id   INTEGER REFERENCES items(id) ON DELETE SET NULL,
  created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE photos_album_items (
  album_id INTEGER NOT NULL REFERENCES photos_albums(id) ON DELETE CASCADE,
  item_id  INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  added_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
  added_at INTEGER NOT NULL,
  PRIMARY KEY (album_id, item_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX photos_album_items_item ON photos_album_items(item_id);

CREATE TABLE photos_album_members (
  album_id INTEGER NOT NULL REFERENCES photos_albums(id) ON DELETE CASCADE,
  user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  can_add  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (album_id, user_id)
) STRICT, WITHOUT ROWID;

-- A web address that works without an account, to look at an album or to send
-- photos to it.
CREATE TABLE photos_links (
  id         INTEGER PRIMARY KEY,
  token      TEXT NOT NULL UNIQUE,
  album_id   INTEGER NOT NULL REFERENCES photos_albums(id) ON DELETE CASCADE,
  upload     INTEGER NOT NULL,             -- 1 to send photos, 0 to look
  created_at INTEGER NOT NULL,
  expires_at INTEGER,                      -- null never
  received   INTEGER NOT NULL DEFAULT 0    -- bytes sent through it
) STRICT;

-- Files that came in through Video Plus, so the same photo is not saved twice.
CREATE TABLE photos_uploads (
  library_id INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
  sha256     TEXT NOT NULL,
  size       INTEGER NOT NULL,
  root       TEXT NOT NULL,
  rel        TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  deleted    INTEGER NOT NULL DEFAULT 0,   -- someone moved it to the bin, so phones do not send it again
  PRIMARY KEY (library_id, sha256)
) STRICT, WITHOUT ROWID;
CREATE INDEX photos_uploads_rel ON photos_uploads(library_id, rel);

-- What an import or upload link knows about a file before it has been scanned.
CREATE TABLE photos_notes (
  library_id INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
  rel        TEXT NOT NULL,
  note       TEXT NOT NULL,                -- JSON, see note
  PRIMARY KEY (library_id, rel)
) STRICT, WITHOUT ROWID;

-- Files that were set aside under a hidden name and can be put back.
CREATE TABLE photos_trash (
  file_id INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  hidden  TEXT NOT NULL                    -- path below the library folder
) STRICT;
CREATE INDEX photos_trash_item ON photos_trash(item_id);

-- AI. owner_id is 0 for shared libraries, so names given in a personal space do
-- not show up for anyone else.
CREATE TABLE photos_people (
  id       INTEGER PRIMARY KEY,
  owner_id INTEGER NOT NULL,
  name     TEXT NOT NULL DEFAULT '',
  hidden   INTEGER NOT NULL DEFAULT 0,
  face_id  INTEGER                         -- the picture to show
) STRICT;

CREATE TABLE photos_faces (
  id        INTEGER PRIMARY KEY,
  item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  owner_id  INTEGER NOT NULL,
  person_id INTEGER REFERENCES photos_people(id) ON DELETE SET NULL,
  fixed     INTEGER NOT NULL DEFAULT 0,    -- a person decided who this is
  grouped   INTEGER NOT NULL DEFAULT 0,    -- 1 once it was compared with the others
  x REAL NOT NULL, y REAL NOT NULL, w REAL NOT NULL, h REAL NOT NULL, -- 0 to 1
  score     REAL NOT NULL,
  vec       BLOB NOT NULL
) STRICT;
CREATE INDEX photos_faces_item ON photos_faces(item_id);
CREATE INDEX photos_faces_person ON photos_faces(person_id);
CREATE INDEX photos_faces_owner ON photos_faces(owner_id);

CREATE TABLE photos_tags (
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  tag     TEXT NOT NULL,
  score   REAL NOT NULL,
  PRIMARY KEY (item_id, tag)
) STRICT, WITHOUT ROWID;
CREATE INDEX photos_tags_tag ON photos_tags(tag);

CREATE TABLE photos_vectors (
  item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
  vec     BLOB NOT NULL
) STRICT;

-- Groups of similar photos that someone looked at and wants to keep.
CREATE TABLE photos_reviewed (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  photos  TEXT NOT NULL,                   -- the ids in order, with commas
  PRIMARY KEY (user_id, photos)
) STRICT, WITHOUT ROWID;
