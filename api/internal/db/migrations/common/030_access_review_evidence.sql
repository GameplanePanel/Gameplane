-- Stored for review only. No evaluator reads the legacy evidence.
ALTER TABLE access_reset_review ADD COLUMN evidence TEXT NOT NULL DEFAULT '{}';
ALTER TABLE access_reset_review ADD COLUMN observed_at TEXT NOT NULL DEFAULT '';
