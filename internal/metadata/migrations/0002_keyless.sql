-- Titles that found nothing before there were sources without a key are tried
-- again on the next scan.
DELETE FROM metadata_state WHERE status = 'unmatched';
