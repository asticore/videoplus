-- Fields a person changed by hand are locked. edited is a set of bits:
-- 1 title, 2 sort title, 4 year, 8 overview, 16 genres.
ALTER TABLE items ADD COLUMN edited INTEGER NOT NULL DEFAULT 0;
-- A file a person renamed keeps its items; scans no longer work them out from
-- its name.
ALTER TABLE files ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;

-- Triggers, so that no scanner or provider has to know about locks. An update
-- that also changes edited is the person's own and passes.
CREATE TRIGGER items_locked AFTER UPDATE OF title, sort_title, year, overview ON items
WHEN NEW.edited <> 0 AND OLD.edited = NEW.edited
BEGIN
  UPDATE items SET
    title = CASE WHEN NEW.edited & 1 THEN OLD.title ELSE NEW.title END,
    sort_title = CASE WHEN NEW.edited & 2 THEN OLD.sort_title ELSE NEW.sort_title END,
    year = CASE WHEN NEW.edited & 4 THEN OLD.year ELSE NEW.year END,
    overview = CASE WHEN NEW.edited & 8 THEN OLD.overview ELSE NEW.overview END
  WHERE id = NEW.id;
END;
CREATE TRIGGER genres_locked_insert BEFORE INSERT ON item_tags
WHEN NEW.kind = 'genre' AND EXISTS (SELECT 1 FROM items WHERE id = NEW.item_id AND edited & 16)
BEGIN
  SELECT RAISE(IGNORE);
END;
CREATE TRIGGER genres_locked_delete BEFORE DELETE ON item_tags
WHEN OLD.kind = 'genre' AND EXISTS (SELECT 1 FROM items WHERE id = OLD.item_id AND edited & 16)
BEGIN
  SELECT RAISE(IGNORE);
END;
