-- Times are Unix milliseconds.

-- Where channels and guides come from.
CREATE TABLE livetv_sources (
  id          INTEGER PRIMARY KEY,
  name        TEXT NOT NULL,
  kind        TEXT NOT NULL CHECK (kind IN ('m3u','file','xtream','hdhomerun','xmltv')),
  url         TEXT NOT NULL DEFAULT '',
  username    TEXT NOT NULL DEFAULT '',
  password    TEXT NOT NULL DEFAULT '',
  user_agent  TEXT NOT NULL DEFAULT '',
  guide_url   TEXT NOT NULL DEFAULT '',    -- set by a person
  guide_found TEXT NOT NULL DEFAULT '',    -- named by the source itself
  max_streams INTEGER NOT NULL DEFAULT 0,  -- set by a person, 0 uses found_max
  found_max   INTEGER NOT NULL DEFAULT 0,  -- told by the source, 0 is unknown
  time_zone   TEXT NOT NULL DEFAULT '',    -- used for Xtream catch-up addresses
  expires_at  INTEGER NOT NULL DEFAULT 0,
  pick_groups INTEGER NOT NULL DEFAULT 0,  -- large list: new groups start hidden
  skipped     INTEGER NOT NULL DEFAULT 0,  -- movies and shows that were left out
  gen         INTEGER NOT NULL DEFAULT 0,
  checked_at  INTEGER NOT NULL DEFAULT 0,
  last_error  TEXT NOT NULL DEFAULT '',
  guide_at    INTEGER NOT NULL DEFAULT 0,
  guide_error TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE livetv_groups (
  id       INTEGER PRIMARY KEY,
  name     TEXT NOT NULL,
  position REAL NOT NULL,
  hidden   INTEGER NOT NULL DEFAULT 0,
  kids     INTEGER NOT NULL DEFAULT 0       -- children and guests may watch
) STRICT;

-- What sources call a group. Renaming or joining groups keeps these.
CREATE TABLE livetv_group_names (
  name     TEXT PRIMARY KEY,
  group_id INTEGER NOT NULL REFERENCES livetv_groups(id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TABLE livetv_guide_channels (
  id        INTEGER PRIMARY KEY,
  source_id INTEGER NOT NULL REFERENCES livetv_sources(id) ON DELETE CASCADE,
  ext_id    TEXT NOT NULL,
  names     TEXT NOT NULL,                 -- one per line
  icon      TEXT NOT NULL DEFAULT '',
  gen       INTEGER NOT NULL,
  UNIQUE (source_id, ext_id)
) STRICT;

CREATE TABLE livetv_programmes (
  id          INTEGER PRIMARY KEY,
  guide_id    INTEGER NOT NULL REFERENCES livetv_guide_channels(id) ON DELETE CASCADE,
  start       INTEGER NOT NULL,
  stop        INTEGER NOT NULL,
  title       TEXT NOT NULL,
  subtitle    TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  category    TEXT NOT NULL DEFAULT '',
  season      INTEGER NOT NULL DEFAULT 0,
  episode     INTEGER NOT NULL DEFAULT 0,
  repeat      INTEGER NOT NULL DEFAULT 0,
  gen         INTEGER NOT NULL,
  UNIQUE (guide_id, start)
) STRICT;
CREATE INDEX livetv_programmes_title ON livetv_programmes(title COLLATE NOCASE, start);

CREATE TABLE livetv_channels (
  id           INTEGER PRIMARY KEY,
  group_id     INTEGER NOT NULL REFERENCES livetv_groups(id),
  name         TEXT NOT NULL,
  number       TEXT NOT NULL DEFAULT '',   -- text, because aerial channels use 5.1
  logo         TEXT NOT NULL DEFAULT '',
  position     REAL NOT NULL,
  hidden       INTEGER NOT NULL DEFAULT 0,
  guide_id     INTEGER REFERENCES livetv_guide_channels(id) ON DELETE SET NULL,
  guide_manual INTEGER NOT NULL DEFAULT 0  -- a person chose it, so matching leaves it alone
) STRICT;
CREATE INDEX livetv_channels_group ON livetv_channels(group_id, position);
CREATE INDEX livetv_channels_guide ON livetv_channels(guide_id);

-- An address that plays a channel. The first that works is used.
CREATE TABLE livetv_streams (
  id             INTEGER PRIMARY KEY,
  source_id      INTEGER NOT NULL REFERENCES livetv_sources(id) ON DELETE CASCADE,
  channel_id     INTEGER NOT NULL REFERENCES livetv_channels(id) ON DELETE CASCADE,
  position       INTEGER NOT NULL DEFAULT 0,
  key            TEXT NOT NULL,            -- stable identity inside the source
  name           TEXT NOT NULL,
  url            TEXT NOT NULL,
  grp            TEXT NOT NULL,
  logo           TEXT NOT NULL DEFAULT '',
  number         TEXT NOT NULL DEFAULT '',
  tvg_id         TEXT NOT NULL DEFAULT '',
  user_agent     TEXT NOT NULL DEFAULT '',
  referrer       TEXT NOT NULL DEFAULT '',
  catchup        TEXT NOT NULL DEFAULT '',
  catchup_source TEXT NOT NULL DEFAULT '',
  catchup_days   INTEGER NOT NULL DEFAULT 0,
  gen            INTEGER NOT NULL,
  missing_at     INTEGER NOT NULL DEFAULT 0, -- no longer in the source since then
  fails          INTEGER NOT NULL DEFAULT 0, -- in a row
  error          TEXT NOT NULL DEFAULT '',
  tried_at       INTEGER NOT NULL DEFAULT 0,
  UNIQUE (source_id, key)
) STRICT;
CREATE INDEX livetv_streams_channel ON livetv_streams(channel_id, position);

CREATE TABLE livetv_rules (
  id         INTEGER PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title      TEXT NOT NULL COLLATE NOCASE,
  channel_id INTEGER REFERENCES livetv_channels(id) ON DELETE CASCADE, -- null is any channel
  new_only   INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE livetv_recordings (
  id           INTEGER PRIMARY KEY,
  user_id      INTEGER REFERENCES users(id) ON DELETE SET NULL,
  rule_id      INTEGER REFERENCES livetv_rules(id) ON DELETE SET NULL,
  channel_id   INTEGER REFERENCES livetv_channels(id) ON DELETE SET NULL,
  channel_name TEXT NOT NULL,
  title        TEXT NOT NULL,
  subtitle     TEXT NOT NULL DEFAULT '',
  description  TEXT NOT NULL DEFAULT '',
  season       INTEGER NOT NULL DEFAULT 0,
  episode      INTEGER NOT NULL DEFAULT 0,
  start        INTEGER NOT NULL,            -- of the programme, without extra time
  stop         INTEGER NOT NULL,
  pad_before   INTEGER NOT NULL DEFAULT 0,
  pad_after    INTEGER NOT NULL DEFAULT 0,
  status       TEXT NOT NULL,               -- scheduled, recording, saving, done, failed, cancelled, trashed, removed
  error        TEXT NOT NULL DEFAULT '',
  library_id   INTEGER NOT NULL DEFAULT 0,
  root         TEXT NOT NULL DEFAULT '',
  rel          TEXT NOT NULL DEFAULT '',
  trashed_at   INTEGER NOT NULL DEFAULT 0,
  created_at   INTEGER NOT NULL
) STRICT;
CREATE INDEX livetv_recordings_due ON livetv_recordings(status, start);

-- An address that gives a list of channels to another app or person.
CREATE TABLE livetv_links (
  id          INTEGER PRIMARY KEY,
  name        TEXT NOT NULL,
  token       TEXT NOT NULL UNIQUE,
  mode        TEXT NOT NULL CHECK (mode IN ('relay','addresses')),
  logins      INTEGER NOT NULL DEFAULT 0,  -- keep private logins in shared addresses
  everything  INTEGER NOT NULL DEFAULT 0,  -- all visible channels
  max_streams INTEGER NOT NULL DEFAULT 0,  -- 0 is no limit of its own
  created_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE livetv_link_groups (
  link_id  INTEGER NOT NULL REFERENCES livetv_links(id) ON DELETE CASCADE,
  group_id INTEGER NOT NULL REFERENCES livetv_groups(id) ON DELETE CASCADE,
  PRIMARY KEY (link_id, group_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE livetv_link_channels (
  link_id    INTEGER NOT NULL REFERENCES livetv_links(id) ON DELETE CASCADE,
  channel_id INTEGER NOT NULL REFERENCES livetv_channels(id) ON DELETE CASCADE,
  PRIMARY KEY (link_id, channel_id)
) STRICT, WITHOUT ROWID;
