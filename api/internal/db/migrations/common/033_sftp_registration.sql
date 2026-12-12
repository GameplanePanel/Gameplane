-- An old remote name does not identify a registration generation. Keep old
-- records for review; only a matching generation can authenticate or appear.
ALTER TABLE sftp_service_tokens ADD COLUMN registration_uid TEXT NOT NULL DEFAULT '';
ALTER TABLE sftp_sessions ADD COLUMN registration_uid TEXT NOT NULL DEFAULT '';
ALTER TABLE sftp_cluster_endpoints ADD COLUMN registration_uid TEXT NOT NULL DEFAULT '';
