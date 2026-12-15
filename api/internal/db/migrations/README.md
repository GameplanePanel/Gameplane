# API database migrations

The API store runs on SQLite (default) or PostgreSQL (`--db-driver=postgres`,
built with `-tags postgres`). `db.Store.Migrate` applies migrations at
startup and records each one in `schema_migrations` under its bare filename
(for example `001_init.sql`).

| Directory | Holds | Applied on |
|---|---|---|
| `sqlite/` | Legacy migrations 001–012, SQLite dialect. **Frozen**: never edit these files. | SQLite |
| `postgres/` | Hand-written PostgreSQL equivalents of 001–012, same filenames, same resulting schema. **Frozen.** | PostgreSQL |
| `common/` | **Every new migration.** One portable file that both drivers run unchanged. | Both |

For each driver, `Migrate` takes that driver's legacy set plus `common/`,
sorts them by filename, and applies whatever is not yet recorded. A version
number used in both the legacy set and `common/` is an error.

## Adding a migration

1. Create `common/<NNN>_<name>.sql` with the next free number. Version 012
   (account-removal cleanup) predates this layout and is the last legacy
   per-driver migration, so shared migrations start at 013.
2. Write SQL that both SQLite and PostgreSQL accept. `TestSharedMigrationsArePortable`
   fails the build on these SQLite-only constructs:
   - `datetime(...)`, `strftime(...)`, `julianday(...)`: store timestamps as
     `TEXT` and bind them from Go (RFC 3339 UTC via `time.RFC3339`, or
     `db.NowTimestamp()` for the older `YYYY-MM-DD HH:MM:SS` columns).
   - `AUTOINCREMENT`: portable identity columns differ per engine, so new
     tables should use application-generated `TEXT` keys.
   - `INSERT OR IGNORE` / `INSERT OR REPLACE`: use `INSERT ... ON CONFLICT (...) DO NOTHING / DO UPDATE`.
   - `COLLATE NOCASE`: compare with `LOWER(...)` in the query instead.
   - `?` placeholders: migrations are run as plain DDL/DML with no parameters.
3. Foreign keys are enforced on PostgreSQL but not on SQLite (the shipped
   DSN leaves `foreign_keys` off). Delete dependent rows in Go rather than
   relying on `ON DELETE`, and don't add a constraint Postgres would enforce
   differently, such as a cascade onto rows SQLite keeps.
4. Statements are split on `;` followed by a newline. Don't end a comment line
   with `;`, and don't use dollar-quoted function bodies.
5. Migrations are append-only: never edit or renumber one that has shipped.

## Pending invitations

Migration 041 extends the account setup records introduced by 039. Existing
single-server records keep their UID fields and the Assigned servers only
role. A null `targets` value identifies these records. Invitations made from
Users store the chosen role and a JSON array of reviewed server identities.
An empty array means panel access only. `token_issuer_id` records who last
issued the link and falls back to the original issuer for pre-041 records.
The recovery checkpoint covers these fields even when renewal leaves the
account and its assignments unchanged.

## Newer schemas (downgrades)

After applying pending migrations, `Migrate` compares `schema_migrations` with
the filenames this binary ships for its driver. If the database records a
migration this binary does not ship, `Migrate` returns an error wrapping
`db.ErrNewerSchema` that names the unknown version(s), and the run is rolled
back: nothing is applied and the API does not start. This guard only exists in
binaries that include it, so it protects rollbacks to such releases, not to
older ones.

`--allow-newer-schema` (env `GAMEPLANE_ALLOW_NEWER_SCHEMA=true`) on `serve`
sets `Store.AllowNewerSchema` and skips the check. Use it only for an emergency
rollback, and remove it once a binary that knows the schema runs again. The
Helm chart has no value for it; on the Deployment, `kubectl set env
deploy/gameplane-api GAMEPLANE_ALLOW_NEWER_SCHEMA=true` sets it and
`GAMEPLANE_ALLOW_NEWER_SCHEMA-` removes it. The override does not undo the
migrations, so the older binary runs against columns and tables it does not
know. Restoring a pre-upgrade backup is the safe path. `bootstrap-admin` and
`rotate-panel-key` do not take the override and refuse a newer schema too.
