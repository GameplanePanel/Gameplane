# Open decisions: shared code repos (spec 051)

All decisions (OD-1 to OD-3) are settled by the maintainer on decision cards, 2026-12-13. Each is asked on a decision card; only the maintainer's answer settles one.

Settled by the maintainer's own words on 2026-12-13 (not by a card):
big duplicates get their own repository and small helpers one shared
repository; the small-helper repository is named `shared` (not `gokit`);
`api-types` waits until spec 039 merges, and so does `shared` (it overlaps
spec 039 too; "for now let just do the spec and wait for merge").

## OD-1: Where do the CRD types live? (SETTLED: A, maintainer 2026-12-13)

- A. `api-types` is the only copy. `operator/api/v1alpha1/` is removed from Gameplane; the operator imports `api-types`, and Gameplane's `make generate`/`make manifests` run controller-gen over it to produce deepcopy (in `api-types`) and the CRD YAML (in Gameplane). (Recommended: one copy, nothing to keep in sync.)
- B. Gameplane keeps `operator/api/v1alpha1/` as the source; a CI job copies it into `api-types` after each merge to master and fails a pull request whose copy drifts. Two copies (one generated), but the CRD workflow inside Gameplane does not change. Picking B amends FR-011 and SC-002 as written there.

**Settled (maintainer picked "Only in api-types" on the decision card, 2026-12-13):** `api-types` is the only copy; `operator/api/v1alpha1/` leaves Gameplane and the operator imports `api-types`.

## OD-2: How does Gameplane itself use the two repositories? (SETTLED: A, maintainer 2026-12-13)

- A. As submodules (`api-types/`, `shared/`) at the Gameplane root, used the way Gameplane's own shared modules are today: each Gameplane module that imports one has a `replace` directive to the submodule path (`../api-types`, as `operator/go.mod` does for `../netguard`) and the submodule is listed in `go.work`, so `GOWORK=off` builds and image builds (which copy the submodule from the repository root, like the other split components) use the checked-out commit. Gameplane builds against that commit, so a CRD field change and its operator code can be built and tested together before `api-types` is tagged. Split repositories import a tagged version. (Recommended: matches the existing split-repository pattern and keeps CRD changes in one Gameplane pull request plus one `api-types` pull request.)
- B. Plain Go dependencies at a tagged version everywhere, no submodule: a CRD change needs the `api-types` pull request merged and tagged before the Gameplane pull request can build.

**Settled (maintainer picked "Submodules in go.work" on the decision card, 2026-12-13):** `api-types/` and `shared/` are submodules at the Gameplane root, listed in `go.work`, with `replace` directives in each Gameplane module that imports them.

## OD-3: How are versions published? (SETTLED: A, maintainer 2026-12-13)

- A. Semver tags (`v0.1.0`, …) pushed by the maintainer after a merge; Dependabot opens the bump pull requests in each consumer. (Recommended: readable versions and automatic bumps; with OD-2 A, Gameplane's own work never waits on a tag.)
- B. No tags: consumers pin the merged master commit (Go pseudo-version) and a session bumps them right after each merge. No wait on the maintainer, but Dependabot cannot track it and versions are unreadable.

**Settled (maintainer picked "Semver tags you push" on the decision card, 2026-12-13, and added in the thread: "same version as the main repos, so if gameplane is v0.7.1 the api-types is too"):** `api-types` and `shared` are tagged with the same version as each Gameplane release (Gameplane `v0.7.1` → `api-types` `v0.7.1` and `shared` `v0.7.1`), pushed by the maintainer at release time (sessions give the exact command). Dependabot opens the bump pull requests in the split repositories. Between releases Gameplane builds against the submodule pointer (OD-2), so its own work never waits on a tag.
