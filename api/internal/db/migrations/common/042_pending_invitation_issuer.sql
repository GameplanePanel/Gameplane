-- A pending setup keeps an account inactive. Deleting the inviter must not
-- remove that protection. SQLite cannot change the original NOT NULL and
-- ON DELETE CASCADE clauses in place. The migrator runs this copy and
-- replacement in a single transaction, with no rows skipped on conflict.
CREATE TABLE pending_invitation_copy (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    issuer_id BIGINT REFERENCES users(id),
    registration_uid TEXT NOT NULL,
    namespace_uid TEXT NOT NULL,
    server_uid TEXT NOT NULL,
    email TEXT NOT NULL,
    session_epoch BIGINT NOT NULL,
    token_hash TEXT UNIQUE,
    expires_at BIGINT NOT NULL DEFAULT 0,
    attempted_at BIGINT NOT NULL DEFAULT 0,
    delivered INTEGER NOT NULL DEFAULT 0,
    primary_role TEXT NOT NULL DEFAULT '@assigned-servers-only',
    targets TEXT,
    token_issuer_id BIGINT
);
INSERT INTO pending_invitation_copy
    (user_id, issuer_id, registration_uid, namespace_uid, server_uid, email, session_epoch,
     token_hash, expires_at, attempted_at, delivered, primary_role, targets, token_issuer_id)
SELECT i.user_id, issuer.id, i.registration_uid, i.namespace_uid, i.server_uid, i.email, i.session_epoch,
       i.token_hash, i.expires_at, i.attempted_at, i.delivered, i.primary_role, i.targets, i.token_issuer_id
FROM member_account_invitations i LEFT JOIN users issuer ON issuer.id = i.issuer_id;

-- Invalid pre-upgrade links must never become claimable again if a user
-- ID is reused. Preserve the original recipient, role and server pins.
UPDATE pending_invitation_copy
SET token_hash = NULL, expires_at = 0, attempted_at = 0, delivered = 0, token_issuer_id = NULL
WHERE issuer_id IS NULL OR (token_issuer_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM users u WHERE u.id = pending_invitation_copy.token_issuer_id
));
DROP TABLE member_account_invitations;
ALTER TABLE pending_invitation_copy RENAME TO member_account_invitations;
