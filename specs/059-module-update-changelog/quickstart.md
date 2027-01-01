# Quickstart: check the feature on a real cluster

Contracts: [file](contracts/changelog-file.md), [cluster objects](contracts/cluster-objects.md), [REST API](contracts/rest-api.md).

## Before you start

- A disposable cluster with this feature: `make images && make dev-up`. Never a production install.
- `oras` and a registry the cluster reads; `make dev-up` gives one on `localhost:5001`.
- A small test module `notes-demo`, pushed with `gp-module package`, in three versions:

| Version | Note |
|---|---|
| 1.0.0 | "First version." |
| 1.1.0 | ordinary, "Faster start." |
| 2.0.0 | **important**, with a command block |

Push only 1.0.0 first. Refresh the source after each push: `kubectl annotate modulesource <source> refresh=$(date +%s) --overwrite`.

## 1. Read before updating (US1)

1. Install 1.0.0 from the Modules page and create two servers; stop one.
2. Push 1.1.0 and 2.0.0, refresh, and click **Upgrade**.
   **Expected**: the note of 2.0.0 first and marked important, then 1.1.0, not 1.0.0. One server "restarts", the other "takes it at its next start". The update button is off.
3. Copy the command block with its button. Close the window.
   **Expected**: still 1.0.0, nothing restarted.
4. Open it again, tick the confirmation, update.
   **Expected**: 2.0.0 installed, and the audit log shows who confirmed, from 1.0.0 to 2.0.0.

## 2. The API refuses too (US1)

On a second copy at 1.0.0, send `POST /modules/<name>/update` with `{"version":"2.0.0"}`.
**Expected**: `409`, `module_update_confirmation_required`, with the notes. The same call with `1.1.0` works. The older `PATCH /modules/<name>` with `{"version":"2.0.0"}` still installs it, and its answer has the notes under `importantNotes`.

## 3. A module that follows waits (US2)

1. Install with `kubectl` without `spec.version`, with only 1.0.0 pushed under a new module name.
2. Push 1.1.0. **Expected**: installs by itself.
3. Push 2.0.0. **Expected**: stays on 1.1.0 and `Ready`, `status.heldUpdate.version` is 2.0.0, servers keep running, and the page says it waits.
4. Push 2.0.1 without an important note. **Expected**: still waits, now for 2.0.1.
5. Confirm in the panel. **Expected**: 2.0.1 installs and `spec.version` is still empty.
6. Repeat step 3 on another copy and confirm with `kubectl patch`, as in the contract.

## 4. Server owners (US3)

1. Sign in as a user who can change one server and cannot see modules.
2. Offer 2.0.0 while the module is at 1.1.0. **Expected**: the server's page shows the note, "not installed yet".
3. Update as admin. **Expected**: the page shows the note as installed.
4. Set another server to `OnRequest` before the update. **Expected**: its page says it still runs 1.1.0.
5. Dismiss. **Expected**: gone for everyone on that server; still in the module's history.
6. Create a new server. **Expected**: no notice.

## 5. History (US4)

Open the history of an installed module, then make the source unreachable and open it again.
**Expected**: the same notes both times.

## 6. Authors (US5)

1. `gp-module validate` on a module without a note for its version. **Expected**: warning, exit code 0.
2. Break the YAML. **Expected**: error with the line, exit code 1.
3. In the module repository, a pull request that raises a version without a note. **Expected**: red, naming the module and version.

## 7. Old and new together (FR-028)

- Install a module without `changelog.yaml`. **Expected**: the window says the author gave no notes; one click updates.
- On v0.6.4, install a module with the file. **Expected**: installs as before.

## 8. With people (SC-003)

Needs five people who run servers. Show each the Project Zomboid update window and ask what to do before updating. At least four must answer correctly within two minutes. Automated tests cannot replace this step.
