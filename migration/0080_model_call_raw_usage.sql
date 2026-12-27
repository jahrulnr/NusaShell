ALTER TABLE model_calls ADD COLUMN raw_input INTEGER;
ALTER TABLE model_calls ADD COLUMN raw_cache_read INTEGER;
ALTER TABLE model_calls ADD COLUMN raw_cache_write INTEGER;
ALTER TABLE model_calls ADD COLUMN raw_cache_creation_input INTEGER;
ALTER TABLE model_calls ADD COLUMN raw_output INTEGER;
ALTER TABLE model_calls ADD COLUMN raw_total INTEGER;
