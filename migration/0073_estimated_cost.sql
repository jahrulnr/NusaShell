-- An unpriced model call can carry a cost estimated from OpenRouter's public
-- price list. The flag tells that estimate from a cost the provider's own
-- rate card or the agent reported; every existing row holds a reported cost
-- or none.
ALTER TABLE model_calls ADD COLUMN cost_estimated INTEGER NOT NULL DEFAULT 0;
