-- Titles whose folder may need new pictures or details. Triggers fill it, so
-- every area that changes a title is covered.
-- They test for the row first: an upsert would override OR IGNORE.
CREATE TABLE sidecar_dirty (
  item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE
) STRICT;

-- What was written into media folders, so only an unchanged copy is replaced.
CREATE TABLE sidecar_files (
  node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  root    TEXT NOT NULL,
  rel     TEXT NOT NULL,
  sha     BLOB NOT NULL,
  PRIMARY KEY (node_id, root, rel)
) STRICT, WITHOUT ROWID;

CREATE TRIGGER sidecar_item_new AFTER INSERT ON items BEGIN
  INSERT INTO sidecar_dirty SELECT new.id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.id);
END;
CREATE TRIGGER sidecar_item_changed AFTER UPDATE OF title, original_title, tagline, overview, year, released, rating, available ON items
WHEN old.title IS NOT new.title OR old.original_title IS NOT new.original_title OR old.tagline IS NOT new.tagline
  OR old.overview IS NOT new.overview OR old.year IS NOT new.year OR old.released IS NOT new.released
  OR old.rating IS NOT new.rating OR old.available IS NOT new.available
BEGIN
  INSERT INTO sidecar_dirty SELECT new.id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.id);
END;
CREATE TRIGGER sidecar_file AFTER INSERT ON item_files BEGIN
  INSERT INTO sidecar_dirty SELECT new.item_id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.item_id);
END;
CREATE TRIGGER sidecar_image_new AFTER INSERT ON item_images BEGIN
  INSERT INTO sidecar_dirty SELECT new.item_id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.item_id);
END;
CREATE TRIGGER sidecar_image_changed AFTER UPDATE ON item_images BEGIN
  INSERT INTO sidecar_dirty SELECT new.item_id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.item_id);
END;
CREATE TRIGGER sidecar_picture_new AFTER INSERT ON item_pictures BEGIN
  INSERT INTO sidecar_dirty SELECT new.item_id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.item_id);
END;
CREATE TRIGGER sidecar_picture_changed AFTER UPDATE ON item_pictures BEGIN
  INSERT INTO sidecar_dirty SELECT new.item_id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.item_id);
END;
CREATE TRIGGER sidecar_picture_gone AFTER DELETE ON item_pictures
WHEN EXISTS (SELECT 1 FROM items WHERE id = old.item_id) BEGIN
  INSERT INTO sidecar_dirty SELECT old.item_id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = old.item_id);
END;
CREATE TRIGGER sidecar_tag AFTER INSERT ON item_tags BEGIN
  INSERT INTO sidecar_dirty SELECT new.item_id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.item_id);
END;
CREATE TRIGGER sidecar_person AFTER INSERT ON item_people BEGIN
  INSERT INTO sidecar_dirty SELECT new.item_id WHERE NOT EXISTS (SELECT 1 FROM sidecar_dirty WHERE item_id = new.item_id);
END;

-- Titles already in the library get their files too.
INSERT INTO sidecar_dirty SELECT id FROM items;
