-- Account changes that another server has not taken yet.
CREATE TABLE network_pending (
  profile_id TEXT NOT NULL,
  server_id  TEXT NOT NULL,
  PRIMARY KEY (profile_id, server_id)
) STRICT, WITHOUT ROWID;
