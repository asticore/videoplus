-- Set when a person agreed to replace the original.
ALTER TABLE convert_tasks ADD COLUMN approved INTEGER NOT NULL DEFAULT 0;
