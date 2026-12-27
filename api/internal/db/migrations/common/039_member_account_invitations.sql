-- Enrollment may only initialize the credential for the exact pending account.
-- Keep its digest, issuer and originating server, never the usable secret.
CREATE TABLE member_account_invitations (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    issuer_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    registration_uid TEXT NOT NULL,
    namespace_uid TEXT NOT NULL,
    server_uid TEXT NOT NULL,
    email TEXT NOT NULL,
    session_epoch BIGINT NOT NULL,
    token_hash TEXT UNIQUE,
    expires_at BIGINT NOT NULL DEFAULT 0,
    attempted_at BIGINT NOT NULL DEFAULT 0,
    delivered INTEGER NOT NULL DEFAULT 0
);
