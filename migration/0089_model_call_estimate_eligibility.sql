-- Whether a later catalog estimate may price this call's nil cost. The
-- decision is saved when the call is recorded — a provider edited afterwards
-- never rewrites what the call could have been priced by. Rows that predate
-- the column are unknown, hence ineligible: their amounts stay untouched.
ALTER TABLE model_calls ADD COLUMN estimate_eligible INTEGER NOT NULL DEFAULT 0;

-- The billing service the call's provider endpoint belonged to at dispatch
-- (openai_api, chatgpt_plan, other; agent calls unknown), so telemetry keeps
-- same provider id + model rows apart after an endpoint edit. Rows that
-- predate the column read unknown and keep every amount they had.
ALTER TABLE model_calls ADD COLUMN service TEXT NOT NULL DEFAULT 'unknown';
