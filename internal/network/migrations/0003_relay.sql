-- Passing copies along a chain of linked servers. Both are off until chosen.
ALTER TABLE network_shares ADD COLUMN relay INTEGER NOT NULL DEFAULT 0;  -- pass this server what other linked servers allow
ALTER TABLE network_shares ADD COLUMN onward INTEGER NOT NULL DEFAULT 0; -- this server may pass ours further
-- route: the servers after server_id, as a JSON list of ids. source: the name of the last one.
ALTER TABLE network_copies ADD COLUMN route TEXT NOT NULL DEFAULT '[]';
ALTER TABLE network_copies ADD COLUMN source TEXT NOT NULL DEFAULT '';
