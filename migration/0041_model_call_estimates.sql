-- Telemetry: an ACP agent turn's output count can be an estimate, and its speed
-- is measured over the span its visible answer text arrived in rather than the
-- turn's duration (migration 0034 kept neither fact).
ALTER TABLE model_calls ADD COLUMN output_estimated INTEGER NOT NULL DEFAULT 0;
ALTER TABLE model_calls ADD COLUMN output_span_ms INTEGER NOT NULL DEFAULT 0;
