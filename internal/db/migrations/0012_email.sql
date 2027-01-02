-- Email is the sign-in name. Accounts from before have none until one is added,
-- and keep signing in by name. held means the address has to be confirmed
-- before the account can sign in.
ALTER TABLE users ADD COLUMN email TEXT COLLATE NOCASE;
ALTER TABLE users ADD COLUMN email_verified INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN email_held INTEGER NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX users_email ON users(email);

CREATE TABLE email_tokens (
  token_hash TEXT PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  email      TEXT NOT NULL COLLATE NOCASE,
  expires_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

-- The address a link approves, for a sign-in from somewhere new.
ALTER TABLE email_tokens ADD COLUMN ip TEXT NOT NULL DEFAULT '';

-- Where each account has signed in from.
CREATE TABLE known_ips (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  ip      TEXT NOT NULL,
  at      INTEGER NOT NULL,
  PRIMARY KEY (user_id, ip)
) STRICT, WITHOUT ROWID;

-- A two-step secret from another server is stored only locked with the
-- password, in sealed, and secret is empty.
ALTER TABLE totp ADD COLUMN sealed BLOB;
