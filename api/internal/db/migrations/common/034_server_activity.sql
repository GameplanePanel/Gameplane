-- Old events identify a display name only and cannot be attached to a workload.
ALTER TABLE audit_scope_targets ADD COLUMN server_uid TEXT NOT NULL DEFAULT '';
CREATE INDEX audit_scope_server_events ON audit_scope_targets(registration_uid, namespace_uid, server_uid, event_id);
