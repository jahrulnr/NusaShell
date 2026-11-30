-- The picks that ride a persona's suggested model: the aggregator upstream
-- of a provider route (beside its effort), and an agent's session options
-- as a JSON [{id, value}] list in apply order. Both empty = none.
ALTER TABLE personas ADD COLUMN upstream TEXT NOT NULL DEFAULT '';
ALTER TABLE personas ADD COLUMN agent_options TEXT NOT NULL DEFAULT '';
