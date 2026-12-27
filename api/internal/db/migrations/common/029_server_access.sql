-- Leave legacy grants identifiable until the fenced activation records their
-- disposition. Only the authoritative primary and its logical local binding
-- match the primary kind. A matching workload assignment has a separate key.
ALTER TABLE users ADD COLUMN suspended INTEGER NOT NULL DEFAULT 0 CHECK (suspended IN (0, 1));

-- The reserved prefix is outside the custom role name grammar.
INSERT INTO roles(name,description,builtin) VALUES
    ('@assigned-servers-only','Assigned servers only',1);

CREATE TABLE access_bindings_new (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role_name TEXT NOT NULL REFERENCES roles(name) ON DELETE RESTRICT,
    cluster TEXT NOT NULL DEFAULT 'local',
    namespace TEXT NOT NULL DEFAULT '*',
    binding_kind TEXT NOT NULL DEFAULT 'legacy' CHECK (binding_kind IN ('primary','workload','legacy')),
    registration_uid TEXT NOT NULL DEFAULT '',
    namespace_uid TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (user_id, role_name, cluster, namespace, binding_kind),
    CHECK (binding_kind <> 'primary' OR (cluster='local' AND namespace='*' AND registration_uid='' AND namespace_uid='')),
    CHECK (binding_kind <> 'workload' OR (registration_uid<>'' AND ((namespace='*' AND namespace_uid='') OR (namespace<>'*' AND namespace_uid<>''))))
);
INSERT INTO access_bindings_new (user_id, role_name, cluster, namespace, binding_kind)
    SELECT b.user_id, b.role_name, b.cluster, b.namespace,
        CASE WHEN b.cluster='local' AND b.namespace='*' AND u.role=b.role_name
             THEN 'primary' ELSE 'legacy' END
    FROM user_role_bindings b LEFT JOIN users u ON u.id=b.user_id;
DROP TABLE user_role_bindings;
ALTER TABLE access_bindings_new RENAME TO user_role_bindings;
CREATE INDEX idx_user_role_bindings_user ON user_role_bindings(user_id);
CREATE UNIQUE INDEX access_one_primary ON user_role_bindings(user_id) WHERE binding_kind='primary';

CREATE TABLE access_reset_state (
    id INTEGER PRIMARY KEY CHECK (id=1),
    active INTEGER NOT NULL CHECK (active IN (0,1)),
    revision BIGINT NOT NULL DEFAULT 1,
    recovery_point TEXT NOT NULL DEFAULT '',
    activated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE server_access_roles (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    grants TEXT NOT NULL,
    retired INTEGER NOT NULL DEFAULT 0 CHECK (retired IN (0,1)),
    template_identity TEXT NOT NULL DEFAULT '',
    revision BIGINT NOT NULL DEFAULT 1
);
CREATE TABLE deleted_server_role_ids (
    id TEXT PRIMARY KEY
);
CREATE TABLE workload_role_scopes (
    role_name TEXT PRIMARY KEY REFERENCES roles(name) ON DELETE CASCADE,
    cluster TEXT NOT NULL,
    namespace TEXT NOT NULL,
    registration_uid TEXT NOT NULL,
    namespace_uid TEXT NOT NULL
);
CREATE TABLE workload_role_inheritance (
    role_name TEXT NOT NULL REFERENCES roles(name) ON DELETE CASCADE,
    server_role_id TEXT NOT NULL REFERENCES server_access_roles(id) ON DELETE RESTRICT,
    PRIMARY KEY (role_name,server_role_id)
);
CREATE TABLE server_access_memberships (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    cluster TEXT NOT NULL,
    namespace TEXT NOT NULL,
    server_name TEXT NOT NULL,
    registration_uid TEXT NOT NULL,
    namespace_uid TEXT NOT NULL,
    server_uid TEXT NOT NULL,
    grants TEXT NOT NULL,
    PRIMARY KEY (user_id,registration_uid,namespace_uid,server_uid)
);
CREATE TABLE server_access_member_roles (
    user_id BIGINT NOT NULL,
    registration_uid TEXT NOT NULL,
    namespace_uid TEXT NOT NULL,
    server_uid TEXT NOT NULL,
    role_id TEXT NOT NULL REFERENCES server_access_roles(id) ON DELETE RESTRICT,
    PRIMARY KEY (user_id,registration_uid,namespace_uid,server_uid,role_id),
    FOREIGN KEY (user_id,registration_uid,namespace_uid,server_uid)
        REFERENCES server_access_memberships(user_id,registration_uid,namespace_uid,server_uid) ON DELETE CASCADE
);
CREATE INDEX server_access_direct_role ON server_access_member_roles(role_id);
CREATE INDEX server_access_inherited_role ON workload_role_inheritance(server_role_id);

-- Names locate a possibly replaced target for Block review. A positive
-- assignment always requires the stored generation and immutable UIDs.
CREATE TABLE access_blocks (
    id TEXT PRIMARY KEY,
    subject_user BIGINT,
    subject_role TEXT,
    cluster TEXT NOT NULL,
    registration_uid TEXT NOT NULL,
    namespace TEXT NOT NULL,
    namespace_uid TEXT NOT NULL,
    server_name TEXT NOT NULL DEFAULT '',
    server_uid TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    selectors TEXT NOT NULL,
    CHECK ((subject_user IS NULL) <> (subject_role IS NULL)),
    CHECK (registration_uid<>'' AND namespace_uid<>''),
    CHECK ((server_name='') = (server_uid=''))
);
CREATE INDEX access_blocks_target ON access_blocks(cluster,namespace,server_name);
CREATE TABLE access_reset_review (
    id TEXT PRIMARY KEY,
    source TEXT NOT NULL,
    subject_id BIGINT,
    cluster TEXT NOT NULL,
    namespace TEXT NOT NULL,
    server_name TEXT NOT NULL DEFAULT '',
    registration_uid TEXT NOT NULL DEFAULT '',
    namespace_uid TEXT NOT NULL DEFAULT '',
    server_uid TEXT NOT NULL DEFAULT '',
    prior_role TEXT NOT NULL DEFAULT '',
    disposition TEXT NOT NULL DEFAULT 'pending',
    decided_by BIGINT,
    decided_at TEXT
);
CREATE INDEX access_review_pending ON access_reset_review(subject_id,cluster,namespace,disposition);

-- Reviewed semantics are local to the panel DB. template_identity represents
-- verified publisher, source and logical module, or an installation-specific
-- identity for a separately reviewed unsigned template.
CREATE TABLE access_template_permissions (
    template_identity TEXT NOT NULL,
    permission_id TEXT NOT NULL,
    definition TEXT NOT NULL,
    grant_json TEXT NOT NULL,
    approval_epoch BIGINT NOT NULL,
    PRIMARY KEY (template_identity,permission_id)
);
CREATE TABLE access_template_contributions (
    template_identity TEXT NOT NULL,
    base_id TEXT NOT NULL,
    permission_id TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('declared','recommendation')),
    PRIMARY KEY (template_identity,base_id,permission_id,source)
);
CREATE TABLE access_template_role_permissions (
    role_id TEXT NOT NULL,
    template_identity TEXT NOT NULL,
    permission_id TEXT NOT NULL,
    PRIMARY KEY (role_id,template_identity,permission_id)
);
CREATE TABLE access_template_suspensions (
    registration_uid TEXT NOT NULL,
    namespace_uid TEXT NOT NULL,
    server_uid TEXT NOT NULL,
    template_identity TEXT NOT NULL,
    permission_id TEXT NOT NULL,
    approval_epoch BIGINT NOT NULL,
    PRIMARY KEY (registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch)
);
