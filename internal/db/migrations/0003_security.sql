-- Two-step sign-in. A row with enabled = 0 is a secret not yet confirmed.
CREATE TABLE totp (
  user_id   INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  secret    TEXT NOT NULL,            -- base32
  enabled   INTEGER NOT NULL DEFAULT 0,
  last_step INTEGER NOT NULL DEFAULT 0, -- a code works once
  recovery  TEXT NOT NULL DEFAULT '[]'  -- JSON list of hashes
) STRICT;

-- Who did what. The name is kept, so entries outlive the account.
CREATE TABLE audit_log (
  id     INTEGER PRIMARY KEY,
  at     INTEGER NOT NULL,
  name   TEXT NOT NULL,
  action TEXT NOT NULL,
  detail TEXT NOT NULL,
  ip     TEXT NOT NULL
) STRICT;
