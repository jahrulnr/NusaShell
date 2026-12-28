-- A call's speed is its output over the time the model had the work. The old
-- column held an agent turn's first-to-last answer-text span, which counted
-- tool runs and collapsed when text arrived in one burst, so its values cannot
-- be carried over: agent rows read unmeasured. A harness row's model time is
-- the request itself.
ALTER TABLE model_calls RENAME COLUMN output_span_ms TO model_ms;
UPDATE model_calls SET model_ms = CASE runtime WHEN 'harness' THEN duration_ms ELSE 0 END;
