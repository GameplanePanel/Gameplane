# Open decisions: Changelog when updating a module (spec 059)

Each decision is asked on a decision card; only the maintainer's answer settles one. All are settled; no decision is open.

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
