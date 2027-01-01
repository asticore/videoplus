-- More details, each with its own lock in items.edited: 32 release date,
-- 64 content rating, 128 studios, 256 original title, 512 tagline.
ALTER TABLE items ADD COLUMN original_title TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN tagline TEXT NOT NULL DEFAULT '';
-- A list with rules fills itself. They are library.Query as JSON.
ALTER TABLE collections ADD COLUMN rules TEXT NOT NULL DEFAULT '';

DROP TRIGGER items_locked;
CREATE TRIGGER items_locked AFTER UPDATE OF title, sort_title, year, overview, released, rating, original_title, tagline ON items
WHEN NEW.edited <> 0 AND OLD.edited = NEW.edited
BEGIN
  UPDATE items SET
    title = CASE WHEN NEW.edited & 1 THEN OLD.title ELSE NEW.title END,
    sort_title = CASE WHEN NEW.edited & 2 THEN OLD.sort_title ELSE NEW.sort_title END,
    year = CASE WHEN NEW.edited & 4 THEN OLD.year ELSE NEW.year END,
    overview = CASE WHEN NEW.edited & 8 THEN OLD.overview ELSE NEW.overview END,
    released = CASE WHEN NEW.edited & 32 THEN OLD.released ELSE NEW.released END,
    rating = CASE WHEN NEW.edited & 64 THEN OLD.rating ELSE NEW.rating END,
    original_title = CASE WHEN NEW.edited & 256 THEN OLD.original_title ELSE NEW.original_title END,
    tagline = CASE WHEN NEW.edited & 512 THEN OLD.tagline ELSE NEW.tagline END
  WHERE id = NEW.id;
END;
CREATE TRIGGER studios_locked_insert BEFORE INSERT ON item_tags
WHEN NEW.kind = 'studio' AND EXISTS (SELECT 1 FROM items WHERE id = NEW.item_id AND edited & 128)
BEGIN
  SELECT RAISE(IGNORE);
END;
CREATE TRIGGER studios_locked_delete BEFORE DELETE ON item_tags
WHEN OLD.kind = 'studio' AND EXISTS (SELECT 1 FROM items WHERE id = OLD.item_id AND edited & 128)
BEGIN
  SELECT RAISE(IGNORE);
END;
