-- How a browser session began. Only 'jwt' is recorded: such a session ends when
-- the identity-aware proxy vouches for someone else. Empty covers every other
-- method and the sessions from before this migration.
ALTER TABLE sessions ADD COLUMN sign_in_method TEXT NOT NULL DEFAULT '';
