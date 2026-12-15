-- Scope previews roll back simulated authorization changes. A short-lived
-- receipt lets any replica compare the previously reviewed effects with live
-- policy while permitting population changes covered by the future rule.
CREATE TABLE workload_preview_receipts (
    token TEXT PRIMARY KEY,
    actor_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    proposal TEXT NOT NULL,
    reviewed TEXT NOT NULL,
    expires_at BIGINT NOT NULL
);
CREATE INDEX workload_preview_receipts_expiry ON workload_preview_receipts(expires_at);
CREATE INDEX workload_preview_receipts_actor ON workload_preview_receipts(actor_id,expires_at);
