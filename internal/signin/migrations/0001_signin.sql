CREATE TABLE signin_pins (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  hash    TEXT NOT NULL
) STRICT;

CREATE TABLE signin_passkeys (
  id            INTEGER PRIMARY KEY,
  credential_id TEXT NOT NULL UNIQUE,  -- base64url
  user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name          TEXT NOT NULL,
  public_key    BLOB NOT NULL,         -- PKIX DER
  counter       INTEGER NOT NULL,
  created_at    INTEGER NOT NULL
) STRICT;

-- Accounts elsewhere that may sign in as a user.
CREATE TABLE signin_identities (
  provider TEXT NOT NULL,              -- 'plex' or the OpenID issuer
  subject  TEXT NOT NULL,
  user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  label    TEXT NOT NULL,
  PRIMARY KEY (provider, subject)
) STRICT;
