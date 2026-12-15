-- Existing single-server invitations keep their original UID pins and role.
-- A general invitation records the selected role and every reviewed server
-- identity. An empty JSON array denotes a panel-only invitation.
ALTER TABLE member_account_invitations ADD COLUMN primary_role TEXT NOT NULL DEFAULT '@assigned-servers-only';
ALTER TABLE member_account_invitations ADD COLUMN targets TEXT;
-- A primary administrator can renew a link on the original issuer's behalf.
ALTER TABLE member_account_invitations ADD COLUMN token_issuer_id BIGINT;
