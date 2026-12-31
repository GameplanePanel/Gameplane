# The API shows and confirms module release notes

`GET /api/v1/modules/{name}/update` lists the release notes between the installed
and the newest version, together with the servers that an update restarts.
`POST /api/v1/modules/{name}/update` updates the module, and refuses to pass an
important or unreadable note until the request confirms it; each confirmation is
in the audit log. `PATCH /api/v1/modules/{name}` works as before and never
refuses. New read-only routes return a module's history and the important notes
that concern one server. Uploaded modules and the module builder keep
`changelog.yaml`.
See [Important release notes](../../docs/template-rollouts.md#important-release-notes).
[PR #1533](https://github.com/GameplanePanel/Gameplane/pull/1533)
