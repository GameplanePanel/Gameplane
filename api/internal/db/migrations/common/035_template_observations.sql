-- An explicit approval can acknowledge a returning definition on an observed
-- workload. Future matching servers have no departure to acknowledge.
CREATE TABLE access_template_observations (
    registration_uid TEXT NOT NULL,
    namespace_uid TEXT NOT NULL,
    server_uid TEXT NOT NULL,
    template_identity TEXT NOT NULL,
    permission_id TEXT NOT NULL,
    approval_epoch BIGINT NOT NULL,
    departure TEXT NOT NULL,
    PRIMARY KEY (registration_uid, namespace_uid, server_uid, template_identity, permission_id, approval_epoch)
);
