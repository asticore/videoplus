-- Pictures a person chose. They win over what a scan or a provider found.
CREATE TABLE item_pictures (
  item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  kind    TEXT NOT NULL,   -- poster, backdrop
  file    TEXT NOT NULL,   -- name in the pictures folder
  PRIMARY KEY (item_id, kind)
) STRICT, WITHOUT ROWID;
