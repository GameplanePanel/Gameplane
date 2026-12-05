-- Existing panel and template definitions retain their original scope.
ALTER TABLE server_access_roles ADD COLUMN target_registration_uid TEXT NOT NULL DEFAULT '';
ALTER TABLE server_access_roles ADD COLUMN target_namespace_uid TEXT NOT NULL DEFAULT '';
ALTER TABLE server_access_roles ADD COLUMN target_server_uid TEXT NOT NULL DEFAULT ''
    CHECK ((target_server_uid='' AND target_registration_uid='' AND target_namespace_uid='') OR
           (target_server_uid<>'' AND target_registration_uid<>'' AND target_namespace_uid<>'' AND template_identity=''));
CREATE UNIQUE INDEX server_access_local_role_name
    ON server_access_roles(target_registration_uid,target_namespace_uid,target_server_uid,LOWER(name))
    WHERE target_server_uid<>'';
