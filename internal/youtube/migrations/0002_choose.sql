-- Which new videos a source downloads. Words are separated by commas.
ALTER TABLE youtube_sources ADD COLUMN only_words TEXT NOT NULL DEFAULT '';
ALTER TABLE youtube_sources ADD COLUMN not_words TEXT NOT NULL DEFAULT '';
ALTER TABLE youtube_sources ADD COLUMN no_shorts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE youtube_sources ADD COLUMN since INTEGER NOT NULL DEFAULT 0; -- milliseconds, 0 for any date
ALTER TABLE youtube_videos ADD COLUMN short INTEGER NOT NULL DEFAULT 0;
