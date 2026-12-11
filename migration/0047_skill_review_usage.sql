-- The pass's own spend (#101): a pass that ran a turn and then failed used to
-- record zeros, so "spent nothing" and "spent 200k then was cut" read alike in
-- the row. These three carry what the pass actually spent — model calls and
-- token sums from the telemetry — and stay 0 for a pass that never started a
-- turn (its last_reason says so) and for rows written before this column.
ALTER TABLE skill_review_state ADD COLUMN last_calls INTEGER NOT NULL DEFAULT 0;
ALTER TABLE skill_review_state ADD COLUMN last_input_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE skill_review_state ADD COLUMN last_output_tokens INTEGER NOT NULL DEFAULT 0;
