# Open decisions: storage choice for game servers (spec 052)

OD-1 to OD-3 are settled by the maintainer on decision cards, 2026-12-21.

Settled by the request itself (maintainer, 2026-12-21): the storage is picked from a dropdown.

Typing a name as the last dropdown entry follows spec 053, where the maintainer chose "Always, as the last list entry" (2026-12-21) for that spec's fields. It is applied here to keep the pickers alike; no card asked it for storage.

## OD-1: Does this spec also move existing servers? (SETTLED: A, maintainer 2026-12-21)

- A. New servers only; moving is a separate spec. (Recommended: creation needs little new code; a move copies live worlds and needs its own failure handling. Backing up and restoring onto a new server already works by hand.)
- B. Include a Move action: stop, copy to the new storage, switch over.

**Settled** (maintainer picked "New servers only, move later"): moving gets its own spec.

## OD-2: Where is the default storage set? (SETTLED: A, maintainer 2026-12-21)

- A. The existing Helm value `operator.gameDataStorage.storageClassName`. (Recommended: it already works.)
- B. A per-cluster setting in the panel, which would need a precedence rule against the Helm value.

**Settled** (maintainer picked "Keep the existing Helm value").

## OD-3: What happens to the StorageClass field in Settings → Resources? (SETTLED: A, maintainer 2026-12-21)

- A. Read-only, showing the real storage; the API refuses changes. (Recommended: the field cannot move data.)
- B. Keep it editable.

A replaces three tests in `web/src/routes/tabs/settings/Resources.test.tsx` that type into the field: "setting storageClassName", "clearing storageClassName leaves storage undefined if no size" and "preserves storage size when setting storageClassName". The card said so.

**Settled** (maintainer picked "Read-only, shows the real storage"): this is the sign-off for replacing exactly those three tests.
