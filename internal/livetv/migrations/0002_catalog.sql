-- Country and languages, so large lists can be filtered. languages is ",eng,fra,".
ALTER TABLE livetv_channels ADD COLUMN country TEXT NOT NULL DEFAULT '';
ALTER TABLE livetv_channels ADD COLUMN languages TEXT NOT NULL DEFAULT '';
CREATE INDEX livetv_streams_tvg ON livetv_streams (source_id, tvg_id);

-- Recording rules that match more than one exact title.
ALTER TABLE livetv_rules ADD COLUMN match TEXT NOT NULL DEFAULT 'exact';
ALTER TABLE livetv_rules ADD COLUMN words TEXT NOT NULL DEFAULT '';
ALTER TABLE livetv_rules ADD COLUMN category TEXT NOT NULL DEFAULT '';
ALTER TABLE livetv_rules ADD COLUMN group_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE livetv_rules ADD COLUMN country TEXT NOT NULL DEFAULT '';
ALTER TABLE livetv_rules ADD COLUMN days INTEGER NOT NULL DEFAULT 0;      -- bit 0 is Sunday, 0 is every day
ALTER TABLE livetv_rules ADD COLUMN from_min INTEGER NOT NULL DEFAULT 0;  -- minutes after midnight
ALTER TABLE livetv_rules ADD COLUMN to_min INTEGER NOT NULL DEFAULT 0;    -- equal to from_min is any time
ALTER TABLE livetv_rules ADD COLUMN zone TEXT NOT NULL DEFAULT '';
ALTER TABLE livetv_rules ADD COLUMN pad_before INTEGER NOT NULL DEFAULT -1;
ALTER TABLE livetv_rules ADD COLUMN pad_after INTEGER NOT NULL DEFAULT -1;

-- The free channels of iptv-org, there from the start. They are downloaded when
-- someone first opens Live TV, and removing the source removes them for good.
INSERT INTO livetv_sources (name, kind, url, guide_url, created_at)
VALUES ('Free channels (iptv-org)', 'm3u', 'iptv-org:', 'https://epg.kanya.io/us/guide.xml.gz,https://epg.kanya.io/ke/guide.xml.gz,https://broadcastatlas.com/guide.xml.gz', 0);
