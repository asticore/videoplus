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
