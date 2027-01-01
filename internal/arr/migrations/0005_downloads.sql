-- What each download is for. It outlives the queue, because a torrent is still
-- shared after its files are in the library, and hides downloads from people
-- who may not see that library.
CREATE TABLE arr_downloads (
  client_id   INTEGER NOT NULL,
  download_id TEXT NOT NULL,              -- lower case
  library_id  INTEGER,                    -- NULL for a download without a library
  private     INTEGER NOT NULL DEFAULT 0, -- its library was for adults
  label       TEXT NOT NULL DEFAULT '',
  at          INTEGER NOT NULL,
  PRIMARY KEY (client_id, download_id)
) STRICT, WITHOUT ROWID;

INSERT OR IGNORE INTO arr_downloads (client_id, download_id, library_id, private, label, at)
  SELECT g.client_id, lower(g.download_id), coalesce(t.library_id, json_extract(g.release, '$.library')), coalesce(t.kind, '') = 'adult', coalesce(t.title, ''), g.added_at
  FROM arr_grabs g LEFT JOIN arr_titles t ON t.id = g.title_id;
INSERT OR IGNORE INTO arr_downloads (client_id, download_id, library_id, private, label, at)
  SELECT c.id, lower(json_extract(h.data, '$.downloadId')), t.library_id, t.kind = 'adult', h.title, h.at
  FROM arr_history h JOIN arr_titles t ON t.id = h.title_id JOIN arr_config c ON c.type = 'client' AND json_extract(c.data, '$.name') = json_extract(h.data, '$.client')
  WHERE h.event = 'grabbed' AND json_extract(h.data, '$.downloadId') <> '' ORDER BY h.id DESC;
