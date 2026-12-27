-- Successful browser sign-ins remain known after logout, expiry, or revocation.
ALTER TABLE users ADD COLUMN last_sign_in_at TEXT;
UPDATE users SET last_sign_in_at = (
    SELECT MAX(s.created_at) FROM sessions s WHERE s.user_id = users.id
);

-- Optional claims belong to the verified issuer/subject that supplied them.
ALTER TABLE oidc_links ADD COLUMN given_name TEXT NOT NULL DEFAULT '';
ALTER TABLE oidc_links ADD COLUMN family_name TEXT NOT NULL DEFAULT '';
ALTER TABLE oidc_links ADD COLUMN picture_url TEXT NOT NULL DEFAULT '';
ALTER TABLE oidc_links ADD COLUMN profile_updated_at TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_oidc_links_user ON oidc_links(user_id);
