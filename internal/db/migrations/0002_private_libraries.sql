-- A library with an owner is private: nobody else sees it, not even an admin,
-- unless they are listed in user_libraries.
ALTER TABLE libraries ADD COLUMN owner_id INTEGER REFERENCES users(id) ON DELETE CASCADE;
