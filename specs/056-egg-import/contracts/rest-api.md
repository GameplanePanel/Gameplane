# Contract: panel routes

Errors use the existing format with a message ID. Cluster and namespace are chosen as for module installation and server routes. Remote clusters use the same path as module upload does today.

| Method and path | Right | Purpose |
|---|---|---|
| `POST /modules/import/inspect` | `modules:manage` | Body: `{egg}` or `{url}`. Answers the egg as text fields, suggested answers, report, official module, existing import of the same egg. Creates nothing |
| `POST /modules/import/convert` | `modules:manage` | Body: `{egg, source, answers}`. Looks up images, answers report, `module.yaml`, `template.yaml`. Creates nothing |
| `POST /modules/import` | `modules:manage` | Same body + `confirmed: true` and the hash of the report that was shown. Creates the module version in the upload source. `409` when the report changed |
| `GET /modules/{name}/import` | `modules:read` | Import record and original egg |
| `POST /modules/{name}/import/check` | `modules:manage` | Fetches the stored link and says whether the egg changed. Only on request (FR-033) |
| `POST /modules/{name}/import/update` | `modules:manage` | Body: `{egg}` or `{fromLink: true}`, `answers`, `resolutions`. With `dryRun=true` answers the differences and conflicts; otherwise `409` while a conflict has no choice |
| `POST /servers/{name}:install` | `servers:write` (FR-016) | Body: `{mode: "retry" \| "reinstall", backupFirst, confirm: <server name>}`; `confirm` for reinstall only |
| `GET /servers/{name}/install` | `servers:read` | Install state |
| `GET /ws/servers/{name}/install/logs` | `servers:read` | Live output; the stored last lines when the pod is gone |

The existing list, install, update, export and delete routes work unchanged. The upload route accepts `egg.json`, `egg.yaml` and `import.json` in a bundle, checks that the record is well formed, and never trusts it: an uploaded export shows "imported, as stated by the file".

## Links

HTTPS only, public addresses only (`netguard.IsPublic` at connection time, for each redirect, at most 3), 1 MiB, 15 seconds, no credentials in the address, no request headers from the caller. The answer never contains the fetched text when it is not an egg.

## Limits

Inspect and convert: 10 per minute and user; 4 image lookups at a time, 20 seconds each.

## Audit

`module.import`, `module.import.update`, `server.install.retry`, `server.install.reinstall`: person, module or server, source (link without query string, or `file`/`paste`), egg checksum. Refusals too.

## Dashboard

Modules page: **Import egg**, for users with `modules:manage`. Steps: source, what it runs, questions, report, done. The window links to the public library's site. Server page: phase "Installing" with output, failure with reason and **Try again**, **Reinstall** in the server's menu, notes "reinstall available" and "takes effect after a reinstall". Create form: acceptance question with link, required settings first. Every text from an egg is shown as text, never as HTML or Markdown.
