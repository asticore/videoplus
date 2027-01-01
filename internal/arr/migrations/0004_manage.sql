-- Files of a show without a folder per season.
ALTER TABLE arr_titles ADD COLUMN flat INTEGER NOT NULL DEFAULT 0;
-- When a movie may be looked for: '' once it is out at home, cinema or announced.
ALTER TABLE arr_titles ADD COLUMN available TEXT NOT NULL DEFAULT '';
