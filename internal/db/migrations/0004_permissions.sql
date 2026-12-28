-- What an account may not do, as JSON (auth.Limits). '{}' means no limits.
ALTER TABLE users ADD COLUMN limits TEXT NOT NULL DEFAULT '{}';
