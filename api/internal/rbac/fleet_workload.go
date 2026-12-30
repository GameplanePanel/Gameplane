package rbac

func (m fleetDefinitions) workloadOperations() {
	cluster := func(op FleetOperation) { m.add(FleetCluster, op) }
	namespace := func(op FleetOperation) { m.add(FleetNamespace, op) }
	for _, item := range []struct{ key, projection string }{
		{"health", "Cluster connectivity, status and version"},
		{"nodes", "Node inventory"},
		{"storage", "Storage inventory"},
		{"usage", "Aggregate capacity and usage without node or workload identities"},
	} {
		cluster(readEffect("cluster:"+item.key+":read", "workloadCluster", item.projection, "Whole registered workload cluster"))
	}
	templateView := view("template", "templates:read")
	cluster(writeEffect("templates:admin", "template", "Authorize executable template configuration", "Also requires create or edit on this cluster", templateView))
	for _, action := range []string{"create", "edit", "delete"} {
		cluster(writeEffect("templates:"+action, "template", action+" a cluster template", "Admission policy and independent review of permission declarations", templateView))
	}

	packageView := view("package", "modules:catalog:read")
	installationView := view("installation", "modules:installed:read")
	cluster(readEffect("modules:catalog:read", "package", "Module catalog and selected package", "Trusted sources"))
	cluster(readEffect("modules:installed:read", "installation", "Installed modules, status and installed locales", "Registered workload cluster"))
	cluster(writeEffect("modules:install", "installation", "Install selected package", "Check package trust and destination collection", packageView, installationView))
	cluster(writeEffect("modules:upgrade", "installation", "Upgrade selected installation", "Check package trust and existing installation", packageView, installationView))
	cluster(writeEffect("modules:uninstall", "installation", "Remove selected installation", "Check installed identity", installationView))
	cluster(writeEffect("modules:author", "package", "Scaffold, validate, preview or export a module draft", "Publishing requires an independent source or template grant", packageView))
	m.variant("modules:author", writeEffect("importInstalledDraft", "installation", "Import an installed module into a draft", "Check source installation", packageView, installationView))

	cluster(readEffect("moduleSources:read", "moduleSource", "Trusted sources and bundle metadata", "Redact credentials"))
	for _, item := range []struct{ key, effect string }{
		{"create", "Create a trusted source"}, {"edit", "Edit a trusted source"},
		{"delete", "Delete a trusted source"}, {"upload", "Upload a bundle"},
		{"removeUpload", "Remove an uploaded bundle"},
	} {
		cluster(writeEffect("moduleSources:"+item.key, "moduleSource", item.effect, "Source validation, trust and recipient policy", view("moduleSource", "moduleSources:read")))
	}

	cluster(readEffect("sftp:endpoint:read", "sftpEndpoint", "Endpoint address and public host-key fingerprint", "Panel session on the selected cluster"))
	cluster(writeEffect("sftp:endpoint:edit", "sftpEndpoint", "Change a remote endpoint and its public host-key fingerprint", "Panel session, remote registration and endpoint validation", view("sftpEndpoint", "sftp:endpoint:read")))
	cluster(readEffect("sftp:tokens:read", "sftpServiceToken", "Active service-token metadata", "Panel session, omit credential values"))
	cluster(writeEffect("sftp:tokens:issue", "sftpServiceToken", "Issue a service token, shown once", "Panel session and two-active-token limit", view("sftpServiceToken", "sftp:tokens:read")))
	cluster(writeEffect("sftp:tokens:revoke", "sftpServiceToken", "Revoke a service token and its dependent sessions", "Panel session, same registration. Rotation also requires issue.", view("sftpServiceToken", "sftp:tokens:read")))
	cluster(readEffect("security:rootOverrides:read", "rootPolicy", "Presence and value of allowRootOverrides", "Missing ConfigMap reads as disabled"))
	for _, action := range []string{"enable", "disable"} {
		cluster(writeEffect("security:rootOverrides:"+action, "rootPolicy", action+" root overrides at next workload start", "Check requested boolean, audit before change, existing Helm-managed ConfigMap", view("rootPolicy", "security:rootOverrides:read")))
	}

	namespace(readEffect("servers:inventory", "server", "Basic identity, placement and status", "Filter actual workloads before counts and pagination"))
	namespace(readEffect("templates:use", "placementTemplate", "Permitted template and creation fields for one placement", "Trusted template ID and verified placement"))
	m.selection("templates:use", FleetSelection{Kind: "template", Required: true})
	namespace(writeEffect("servers:create", "placementTemplate", "Provision a server at the selected placement", "Check creation fields, protected overrides and placement eligibility", view("placementTemplate", "templates:use", "templates:read")))
	namespace(readEffect("audit:scope:read", "scope", "Attributable redacted audit events", "Omit ambiguous, cross-scope and panel events before counting"))
	namespace(readEffect("bindings:read", "binding", "Scoped assignments", "Only authorized subjects, scope and definitions"))
	for _, action := range []string{"assign", "revoke"} {
		namespace(writeEffect("bindings:"+action, "binding", action+" a scoped role binding", "Check subject, full delegation ceiling and retirement. Replacing a binding checks both sides.", view("binding", "bindings:read"), view("scopeRole", "scopeRoles:read")))
	}
	namespace(readEffect("scopeRoles:read", "scopeRole", "Scoped role definition and selected server roles", "Respect scope eligibility"))
	for _, action := range []string{"create", "edit", "delete"} {
		namespace(writeEffect("scopeRoles:"+action, "scopeRole", action+" a scoped role definition", "Verify old and new grants across all affected bindings including future matches. Assigned roles cannot be deleted.", view("scopeRole", "scopeRoles:read")))
	}

	namespace(readEffect("destinations:use", "destination", "Minimal usable backup destination choices", "Approved identity in the selected namespace"))
	m.selection("destinations:use", FleetSelection{Kind: "destination", Required: true})
	for _, item := range []struct{ key, effect, checks string }{
		{"create", "Create a backup destination with an optional initial credential", "Verify identity and nonexistence atomically"},
		{"edit", "Edit destination settings", "Check retained credential recipient and changed fields"},
		{"delete", "Delete an existing destination", "Verify destination identity"},
		{"replaceCredential", "Replace a destination credential", "Validate endpoint and credential presence"},
	} {
		namespace(writeEffect("destinations:"+item.key, "destination", item.effect, item.checks, view("destination", "destinations:read")))
	}

	namespace(writeEffect("dns:publish", "dnsZone", "Publish a new server hostname in a selected DNS zone", "Also requires the hostname edit or server creation. Names already published stay.", view("server", "server.view")))
	m.selection("dns:publish", FleetSelection{Kind: "dnsZone", Required: true})

	for _, backend := range []string{"node", "server"} {
		scope := FleetCluster
		if backend == "server" {
			scope = FleetNamespace
		}
		prefix := "captures:" + backend + ":"
		target := backend + "Capture"
		guard := "Resolve the trusted backend and target UID. Enforce feature, retention and host policy."
		m.add(scope, readEffect(prefix+"read", target, "Redacted capture metadata and status", guard))
		required := view(target, prefix+"read")
		m.add(scope, readEffect(prefix+"download", target, "Raw packet capture contents", guard, required))
		for _, action := range []string{"enable", "disable", "start", "stop", "delete"} {
			checks := guard
			if backend == "node" && (action == "enable" || action == "disable") {
				checks += " Host diagnostic opt-in and opt-out require the cluster-wide admin guard."
			}
			m.add(scope, writeEffect(prefix+action, target, action+" "+backend+" capture", checks, required))
		}
	}
}
