# Open decisions: Changelog when updating a module (spec 059)

Each decision is asked on a decision card; only the maintainer's answer settles one. OD-1 to OD-3 are settled. OD-4 is built as picked by the coordinating Claude session and waits for the maintainer's word.

## OD-1: What happens to modules that update by themselves? (SETTLED: A, maintainer 2026-12-25)

A module installed without a fixed version takes each new version with no click, so there is no moment to show notes. Modules installed from the panel have a fixed version and are not concerned.

- A. Hold only the versions marked important until an admin confirms; ordinary versions still arrive by themselves. (Recommended: Project Zomboid 2.0.0 loses the world if it installs before the owner copies it. The cost is that such an install can stay behind until someone looks.)
- B. Update anyway and show the notes afterwards. Nothing waits, but the notes come too late for steps that must happen first.
- C. Leave these modules alone; only updates started in the panel show notes.

**Settled (maintainer picked "Hold them until confirmed" on the decision card, 2026-12-25):** important versions wait for an admin; ordinary ones still arrive by themselves.

Affects User Story 2, FR-015 to FR-018 and SC-001.

## OD-2: Do important notes also show on the pages of the servers concerned? (SETTLED: A, maintainer 2026-12-25)

- A. Yes, as soon as the update is offered and, after it, until someone dismisses them. (Recommended: the person who updates the module is often not the one who must act on the server.)
- B. No, only on the Modules page. Smaller, but whoever updates must pass the information on.

**Settled (maintainer picked "Yes, before and after the update" on the decision card, 2026-12-25):** server pages show important notes before and after the update.

Affects User Story 3 and FR-019 to FR-022.

## OD-3: Is this built now or after spec 039 merges? (SETTLED 2026-12-25: A)

Raised by the plan. Spec 039 rewrites the Modules page, the server page, the module API and part of the Module reconciler, which this feature also changes. It also replaces the permissions.

- A. After spec 039 merges, as decided for spec 048. (Recommended: built once, on the new permissions. Until then updates still show no notes.)
- B. Now. Notes arrive sooner, but spec 039 gets new conflicts and the permissions are redone later.

Affects only the start date and the first task, not the design.

**Settled**: A, by the maintainer on 2026-12-25. No code before spec 039 is on `master`; the first task checks the plan's facts again on that code.

## OD-4: How does the API refuse an unconfirmed update without breaking v1? (PICKED 2026-12-31: A, by the coordinating Claude session; the maintainer can still change it before the merge)

The plan made the existing call `PATCH /modules/{name}` refuse an important update. Since 0.7.0 the API is versioned, and v1 may not start refusing a request that it accepted before ([API versioning](../../docs/api-versioning.md)).

- A. The existing call stays exactly as it is, and its answer names the important notes that were passed over. A new v1 call, `POST /modules/{name}/update`, refuses without a confirmation. The dashboard uses only the new call. (Recommended: follows the versioning rule. A script that uses the old call can still install an important version unconfirmed.)
- B. Give the route a v2 that refuses. Same effect for scripts on v1, but `/api/v2` would start with a single route.
- C. Let the existing call refuse and record it as an allowed break of v1. Scripts are protected too, but the versioning rule is broken in its first release.

Affects FR-013, SC-001, `contracts/rest-api.md` and tasks T015, T017 and T030.
