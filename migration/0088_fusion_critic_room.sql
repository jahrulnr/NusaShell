-- What a fusion's critic keeps between two reviews (#529): 'new' empties its
-- room before each review, 'reuse' keeps the earlier ones. A review is now a
-- turn in the critic's own room, so the purpose the one-shot reviews recorded
-- goes away and their rows count as turns.
ALTER TABLE fusions ADD COLUMN critic_room TEXT NOT NULL DEFAULT 'new' CHECK (critic_room IN ('new', 'reuse'));
UPDATE model_calls SET purpose = 'turn' WHERE purpose = 'critic';
