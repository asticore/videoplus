-- A closed library is seen only by the accounts in user_libraries, admins
-- included. It has an owner too, so it counts as private everywhere else.
ALTER TABLE libraries ADD COLUMN closed INTEGER NOT NULL DEFAULT 0;
