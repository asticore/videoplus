-- The password music apps sign in with. The Subsonic protocol sends an MD5 of
-- the password and a salt, so this one has to be readable. It is made by the
-- server and opens nothing but the music.
CREATE TABLE music_apps (
  user_id  INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  password TEXT NOT NULL
) STRICT;
