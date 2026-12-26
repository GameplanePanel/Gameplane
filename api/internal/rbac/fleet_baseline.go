package rbac

// baselineOperations records the effects of the 25 keys at aa3b64f9.
// Reusing an operation description here does not authorize every endpoint
// with that description. The historical method, path, fields, target and
// credential are all part of deciding whether the old grant contributes.
func (m fleetDefinitions) baselineOperations() {
	historical := func(scope FleetScope, key string, effects []FleetOperation, granular ...string) {
		for _, id := range granular {
			p, ok := m[id]
			if !ok || p.Baseline {
				panic("unknown granular fleet permission " + id)
			}
			effects = append(effects, p.Operations...)
		}
		if _, exists := m[key]; exists {
			panic("duplicate baseline fleet permission " + key)
		}
		m[key] = FleetPermission{Key: key, Scope: scope, Baseline: true, Operations: effects}
	}

	historical(FleetPanel, "users:read", []FleetOperation{
		readEffect("baselineAccountBindings", "account", "Account's historical role binding rows", "Project only authorized rows"),
	}, "users:list", "users:profile:read", "userTokens:read")
	historical(FleetPanel, "users:manage", []FleetOperation{
		writeEffect("baselineAssignBinding", "binding", "Assign an existing scoped role", "Check target and role ceiling", view("binding", "bindings:read"), view("scopeRole", "scopeRoles:read")),
		writeEffect("baselineRevokeBinding", "binding", "Remove a scoped role", "Protect the logical primary binding", view("binding", "bindings:read"), view("scopeRole", "scopeRoles:read")),
	}, "users:invite", "users:create", "users:edit", "users:delete", "users:resetPassword", "users:assignRole", "userTokens:revoke", "userSftp:read", "userSftp:revokeKey", "userSftp:revokePassword")
	historical(FleetPanel, "roles:read", []FleetOperation{
		readEffect("panelRoleCatalog", "panelRole", "Ordinary roles and their permission catalog", "Redact protected grant detail"),
	})
	historical(FleetPanel, "roles:manage", nil, "roles:create", "roles:edit", "roles:delete")
	historical(FleetPanel, "audit:read", []FleetOperation{
		readEffect("panelAudit", "audit", "Installation audit records", "Apply audit redaction"),
	})
	historical(FleetPanel, "config:read", nil, "config:general:read", "config:notifications:read", "config:modRegistries:read", "config:telemetry:read", "config:i18n:read", "config:auth:read", "security:rootOverrides:read")
	historical(FleetPanel, "config:manage", nil, "config:general:manage", "config:notifications:manage", "config:modRegistries:manage", "config:telemetry:manage", "config:i18n:manage", "config:notifications:test", "config:notifications:replaceCredential", "config:notifications:removeCredential", "config:modRegistries:replaceCredential", "config:modRegistries:removeCredential", "security:rootOverrides:enable", "security:rootOverrides:disable")
	historical(FleetPanel, "cluster:manage", nil, "cluster:register", "cluster:remove", "cluster:configureGateway", "cluster:joinNode", "cluster:issueKubeconfig", "cluster:replaceKubeconfig", "sftp:endpoint:read", "sftp:endpoint:edit", "sftp:tokens:read", "sftp:tokens:issue", "sftp:tokens:revoke")

	historical(FleetCluster, "cluster:read", nil, "cluster:health:read", "cluster:nodes:read", "cluster:storage:read", "cluster:usage:read")
	historical(FleetCluster, "templates:read", []FleetOperation{
		readEffect("baselineTemplateRead", "template", "Cluster GameTemplate objects and eligible placement choices", "Verify placement on create"),
	})
	historical(FleetCluster, "templates:write", nil, "templates:create", "templates:edit", "templates:delete")
	historical(FleetCluster, "modules:read", []FleetOperation{
		readEffect("builderArchetypes", "package", "Available builder archetypes", "Read-only builder endpoint"),
	}, "modules:catalog:read", "modules:installed:read", "moduleSources:read")
	historical(FleetCluster, "modules:manage", nil, "modules:install", "modules:upgrade", "modules:uninstall", "modules:author", "moduleSources:create", "moduleSources:edit", "moduleSources:delete", "moduleSources:upload", "moduleSources:removeUpload")

	serverView := view("server", "server.view")
	placementView := view("placementTemplate", "templates:use", "templates:read")
	historical(FleetNamespace, "servers:read", []FleetOperation{
		readEffect("baselineServerRead", "server", "Server object and historically readable logs, players, events, pod and file data", "Check actual route, field and underlying action or projection. Enforce current Blocks and credential limits."),
		readEffect("baselineSftpRead", "serverPath", "Read files over SFTP", "Require sftp.connect and the effective operation on the canonical path", serverView),
	})
	historical(FleetNamespace, "servers:write", []FleetOperation{
		writeEffect("baselineServerMutation", "server", "Edit settings and perform legacy server operations and file writes", "Resolve every underlying action, its specific view and selectors. Protect generic saves, paths, fields and owner-only operations.", serverView),
		writeEffect("baselineServerCreate", "placementTemplate", "Create a server", "Validate chosen template and protected creation fields", placementView),
		writeEffect("baselineSftpWrite", "serverPath", "Change files over SFTP", "Require sftp.connect and all underlying path actions and views", serverView),
	})
	historical(FleetNamespace, "servers:console", []FleetOperation{
		writeEffect("console.send", "server", "Send raw game-console input", "Raw commands may invoke independent game moderation", serverView, view("server", "logs.live")),
	})
	historical(FleetNamespace, "servers:security", []FleetOperation{
		writeEffect("changeServerSecurity", "securityField", "Change a protected security override", "Require ordinary field edit, scoped fleet authority and applicable root policy", serverView, view("securityField", "settings.security.view")),
		writeEffect("createServerSecurity", "placementTemplate", "Set protected fields during create or clone", "Check actual creation fields, source on clone, and root policy", placementView),
	})
	m.selection("servers:security", FleetSelection{Kind: "securityField", Fields: []string{"runAsUser", "runAsGroup", "fsGroup", "volumeOwnershipCheck"}})

	historical(FleetNamespace, "backups:read", []FleetOperation{
		readEffect("backups.view", "sourceServer", "Backup metadata", "Verify source UID"),
		readEffect("restores.view", "destinationServer", "Restore metadata", "Verify destination UID"),
		readEffect("backups.download", "sourceServer", "Complete backup archive", "Preserve download credential and source limits", view("sourceServer", "server.view"), view("sourceServer", "backups.view")),
	})
	historical(FleetNamespace, "backups:write", []FleetOperation{
		writeEffect("backups.create", "sourceServer", "Create a backup", "Verify destination identity and all strategy effects", view("sourceServer", "server.view"), view("sourceServer", "backups.view")),
		writeEffect("backups.delete", "sourceServer", "Delete a backup", "Verify source identity", view("sourceServer", "server.view"), view("sourceServer", "backups.view")),
	})
	restoreTarget := view("destinationServer", "server.view")
	restoreView := view("destinationServer", "restores.view")
	sourceData := view("sourceServer", "backups.download")
	historical(FleetNamespace, "backups:restore", []FleetOperation{
		writeEffect("restores.upload", "destinationServer", "Stage an uploaded archive", "Bind staging to the existing server and restore UID", restoreTarget, restoreView),
		writeEffect("confirmStagedArchive", "destinationServer", "Confirm a staged overwrite", "Verify restore UID, generation, status and destination UID", restoreTarget, restoreView),
		writeEffect("restoreStoredBackup", "destinationServer", "Overwrite a server from a stored backup", "Verify both server identities and the source archive", restoreTarget, restoreView, view("sourceServer", "server.view"), view("sourceServer", "backups.view"), sourceData),
		writeEffect("restores.createNew", "placementTemplate", "Recover a backup into a new server", "Require destination provisioning and archive authority", placementView, view("sourceServer", "server.view"), view("sourceServer", "backups.view"), sourceData),
	})
	historical(FleetNamespace, "schedules:read", []FleetOperation{
		readEffect("schedules.view", "server", "Backup schedule metadata", "Verify server and schedule identity"),
	})
	historical(FleetNamespace, "schedules:write", []FleetOperation{
		writeEffect("changeSchedule", "server", "Create, edit, pause, resume, retarget or remove a schedule", "Authorize each changed field and resulting strategy effects. Retarget checks both servers.", serverView, view("server", "schedules.view")),
	})
	historical(FleetNamespace, "destinations:read", []FleetOperation{
		readEffect("baselineDestinationRead", "destination", "Destination identity, URL and credential presence", "Stored secret values stay write-only"),
	})
	historical(FleetNamespace, "destinations:manage", nil, "destinations:create", "destinations:edit", "destinations:delete", "destinations:replaceCredential")
	historical(FleetNamespace, "captures:manage", nil,
		"captures:server:read", "captures:server:enable", "captures:server:disable", "captures:server:start", "captures:server:stop", "captures:server:download", "captures:server:delete",
		"captures:node:read", "captures:node:enable", "captures:node:disable", "captures:node:start", "captures:node:stop", "captures:node:download", "captures:node:delete")
}
