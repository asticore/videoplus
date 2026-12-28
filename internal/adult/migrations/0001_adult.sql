-- Accounts an admin allowed, each with its own PIN.
CREATE TABLE adult_allowed (
  user_id  INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  pin_hash TEXT NOT NULL
) STRICT;

-- Accounts that have typed their PIN and are not locked again yet.
CREATE TABLE adult_unlocked (
  user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL
) STRICT;

-- An adult library is closed however it was added.
CREATE TRIGGER adult_close AFTER INSERT ON libraries WHEN NEW.kind = 'adult'
BEGIN
  UPDATE libraries SET closed = 1,
    owner_id = coalesce(NEW.owner_id, (SELECT id FROM users WHERE role = 'admin' ORDER BY id LIMIT 1))
  WHERE id = NEW.id;
END;

-- Accounts that may never open the area: children, those with an age limit, and
-- those the area is switched off for.
CREATE VIEW adult_barred AS SELECT id FROM users WHERE role = 'child'
  OR role <> 'admin' AND (coalesce(json_extract(limits, '$.maxAge'), 0) > 0
    OR EXISTS (SELECT 1 FROM json_each(limits, '$.blockedModules') WHERE value = 'adult'));

CREATE TRIGGER adult_limited AFTER UPDATE OF limits ON users
WHEN NEW.id IN (SELECT id FROM adult_barred)
BEGIN
  DELETE FROM adult_unlocked WHERE user_id = NEW.id;
  DELETE FROM user_libraries WHERE user_id = NEW.id AND library_id IN (SELECT id FROM libraries WHERE kind = 'adult');
END;

-- Only an unlocked account that is not barred can be given one.
CREATE TRIGGER adult_guard BEFORE INSERT ON user_libraries
WHEN (SELECT kind FROM libraries WHERE id = NEW.library_id) = 'adult'
  AND (NEW.user_id IN (SELECT id FROM adult_barred)
    OR NOT EXISTS (SELECT 1 FROM adult_unlocked u JOIN adult_allowed a ON a.user_id = u.user_id WHERE u.user_id = NEW.user_id))
BEGIN
  SELECT RAISE(IGNORE);
END;

CREATE TRIGGER adult_child AFTER UPDATE OF role ON users WHEN NEW.role = 'child'
BEGIN
  DELETE FROM adult_allowed WHERE user_id = NEW.id;
  DELETE FROM adult_unlocked WHERE user_id = NEW.id;
  DELETE FROM user_libraries WHERE user_id = NEW.id AND library_id IN (SELECT id FROM libraries WHERE kind = 'adult');
END;

-- Deleting an account must not take the adult libraries with it.
CREATE TRIGGER adult_owner BEFORE DELETE ON users
BEGIN
  UPDATE libraries SET owner_id = (SELECT id FROM users WHERE role = 'admin' AND id <> OLD.id ORDER BY id LIMIT 1)
  WHERE kind = 'adult' AND owner_id = OLD.id;
END;
