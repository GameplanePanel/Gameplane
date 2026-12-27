CREATE TABLE workload_permission_targets (
    role_name TEXT NOT NULL,
    permission TEXT NOT NULL,
    target_uid TEXT NOT NULL CHECK(target_uid <> ''),
    PRIMARY KEY (role_name,permission,target_uid),
    FOREIGN KEY (role_name,permission) REFERENCES role_permissions(role_name,permission) ON DELETE CASCADE
);

-- Only requests whose backend verified every subject at a single workload
-- scope have an index row. Raw paths and request parameters are not evidence.
CREATE TABLE audit_scope_targets (
    event_id BIGINT PRIMARY KEY REFERENCES audit_events(id) ON DELETE CASCADE,
    registration_uid TEXT NOT NULL,
    namespace_uid TEXT NOT NULL,
    operation TEXT NOT NULL,
    subject TEXT NOT NULL
);
CREATE INDEX audit_scope_events ON audit_scope_targets(registration_uid,namespace_uid,event_id);
