# Open decisions: restore safety backup (spec 049)

OD-1 to OD-5 are settled. OD-4's repository order (own repository first, then namespace) is the maintainer's recommended option and is implemented; the maintainer is still validating it.

## OD-1: Should a restore take a recovery point first? (SETTLED: A, maintainer 2026-12-01)

- A. Yes, automatic safety backup: the operator snapshots the current data, waits, records the ID in `Restore.status`, and names it in the failure message. (Recommended)
- B. Only require a recent Succeeded backup at the confirm step.
- C. Restore into a staging claim and swap.

**Settled (maintainer picked A on the decision card, 2026-12-01):** automatic recovery point. If it fails the restore does not start and fails with a clear message; the server stays suspended as today.

## OD-2: Should a running restore survive its source Backup being deleted? (SETTLED: A, maintainer 2026-12-01)

- A. Yes, the restore keeps its copy: once the snapshot is pinned, what it needs from the Backup is copied into `Restore.status.source`. (Recommended)
- B. Keep the forget wait open while a restore pins the snapshot.

**Settled (maintainer picked A on the decision card, 2026-12-01):** the Restore keeps its copy and no longer fails on NotFound after pinning. The 45-minute forget cap is unchanged.

## OD-3: How are recovery points cleaned up? (SETTLED: keep N days, chart setting; maintainer 2026-12-01)

- A. Leave them; document `restic forget --tag gameplane-pre-restore`.
- B. Forget a recovery point when its Restore is deleted or after N days.
- C. Keep N days, chart setting.

**Settled (maintainer picked "Keep N days, chart setting", 2026-12-01):** `backups.preRestoreRecoveryPoint.keepDays`, default 7. 0 keeps them, like `api.audit.retentionDays: 0`. The removal does not depend on the Restore: each recovery point gets a suspended, unowned forget Job that the operator starts after N days.

## OD-4: Should upload restores take a recovery point? (SETTLED: yes, own repository first, then namespace; maintainer 2026-12-01, order to be validated)

Options as recorded when OD-4 was open (the card's exact wording of the options not picked is not recorded in this spec):

- Yes, when a destination exists: snapshot into the namespace's backup destination; without one, proceed as before and say so. (Picked)
- Require a recent Succeeded backup at the API confirm step instead (needs spec 039 permissions).

**Settled (maintainer picked "Yes, when a destination exists", 2026-12-01; repository order "own repository first, then namespace" is the maintainer's recommended option, being validated):** an upload restore takes a recovery point into the server's own backup repository, the Secret named by `GameServer.spec.backupPolicy.repoRef`, when that Secret exists with `repo` and `password`. Otherwise it uses the namespace's backup destination when there is a usable one (labelled Secret with `repo` and `password`, first by name; modpack `backupFirst` uses the same label and order but does not skip incomplete Secrets). With neither it proceeds as before; the `RecoveryPoint` condition and the docs say so, and the condition names an own repository or labelled Secrets skipped for a missing key (for example destinations saved under the legacy `url` key).

**Maintainer to validate:** the order "own repository first, then namespace". It puts the recovery point next to the server's own Backups and covers a server with its own backup policy but no destination in its namespace. If the validation rejects it, the destination-only rule is restored by dropping the own-repository lookup; nothing else depends on it.

## OD-5: Should the safety backup be switchable, or always on? (SETTLED: C, chart setting, on by default; maintainer 2026-12-01)

Options on the card: A and B (their wording is not recorded in this spec; the question set "always on" against a setting) and C, "Chart setting, on by default" (picked).

**Settled (maintainer picked option C, "Chart setting, on by default", 2026-12-01):** `backups.preRestoreRecoveryPoint.enabled`, default `true`, operator flag `--backup-pre-restore-recovery-point`. Off restores as before.
