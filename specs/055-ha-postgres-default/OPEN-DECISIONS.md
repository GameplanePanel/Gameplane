# Open decisions: new installs on a highly available PostgreSQL (spec 055)

Each decision is asked on a decision card; only the maintainer's answer settles one. OD-5 and OD-6 are open.

## OD-1: Where does the highly available PostgreSQL come from? (SETTLED, maintainer 2026-12-22)

**Settled** (maintainer picked "CloudNativePG, installed first"): the user installs CloudNativePG with its own command, as with cert-manager, and the Gameplane chart then creates the database. Its chart is 229 kB packaged, too large to ship inside ours.

## OD-2: What does a one-machine home install get? (SETTLED, maintainer 2026-12-22)

**Settled** (maintainer picked "PostgreSQL, 1 copy in the home guide"): the default stays 3 copies everywhere; the homelab guide sets 1. SQLite stays a setting.

## OD-3: Does "all new installs" include the standalone panel? (SETTLED, maintainer 2026-12-22)

**Settled** (maintainer picked "Helm yes, Docker Compose stays SQLite"): a standalone panel on Kubernetes gets the same database. Docker Compose has one host and keeps SQLite. Both keep one panel process.

## OD-4: What happens to existing SQLite installs? (SETTLED by the request, 2026-12-23)

An upgrade never moves them or makes them look empty.

## OD-5: Are database backups on by default, and where do they go? (SETTLED by the maintainer, 2026-12-23)

The maintainer chose option A on the decision card: "Daily, inside the cluster, S3 optional".

Three copies do not help when the database is deleted or the cluster is lost. Gameplane cannot know a place outside the cluster at install time.

- A. A daily backup into a separate volume in the same cluster, on from the first day, keeping 7 days; sending backups to S3-compatible storage is a setting. (Recommended: every install can undo a deletion or a bad change with no setup. It does not survive losing the cluster until the user sets the outside storage, and the install notes say so.)
- B. Only to S3-compatible storage, off until the user sets it. Restores to any point in time. Nothing protects an install whose admin never sets it up, and home users without such storage have nothing.
- C. Off, with a documented manual command only. The smallest change, and the closest to SQLite today.

Affects FR-021, FR-023 and User Story 3.

## OD-6: Does this feature include a way to move an existing SQLite panel to PostgreSQL? (SETTLED by the maintainer, 2026-12-23)

The maintainer chose option A on the decision card: "No, moving gets its own spec".

- A. No. Existing panels stay on SQLite, and moving gets its own spec. (Recommended: moving touches every table, the audit log's integrity chain and encrypted credentials, and needs its own way back. The new default does not depend on it.)
- B. Yes, a command the admin runs with the panel stopped. Existing users can get the new protection, and this feature ships later.

Affects FR-026.

## OD-7: What happens when the chart is rendered without access to the cluster and no database is named? (SETTLED by the maintainer, 2026-12-23)

The maintainer chose option A on the decision card: "They must write it down".

Raised by the plan ([research R1](research.md#renders-that-cannot-see-the-cluster-od-7)). Argo CD and `helm template` cannot see whether SQLite data exists. Helm and Flux can, and are not affected.

- A. The render stops and names the setting. (Recommended: the running panel is not touched. The cost is one more line for new Argo CD installs too.)
- B. The render assumes a new install, and the panel refuses to start when it finds a SQLite volume. New installs need nothing extra. An existing one that forgets the line has a stopped panel, and pruning could delete its SQLite volume.

Affects FR-001, FR-014, FR-015 and User Story 2.

## OD-8: The chart no longer fits a k3s `HelmChart` that embeds it (SETTLED by the maintainer, 2026-12-24)

The maintainer wrote: "for now spec 055 dont change a thing we will fix later on 0.7.0".

Raised by the implementation ([research R12](research.md#r12-chart-size)). With the database backups the packaged chart is 199,119 bytes, and a k3s `HelmChart` with inline chart content holds 196,608. Removing the field help text from the chart's CRD copy (#1397) or splitting the chart would bring it back under the limit.

- This feature does not change the chart for its size, and its chart check does not test the size.
- The size has to be back under the limit before 0.7.0 is released. Until then a chart built from `master` cannot be embedded in a k3s `HelmChart`; installs from the registry are not affected.
- **Closed on 2026-12-24.** The maintainer then chose "First sentence, on every field" for #1397 and merged it the same day: the chart's own CRD copy keeps the first sentence of each field description. That takes about 30 kB off the package, which leaves the chart with the backups near 169 kB, under the limit.
- **Settled for good by spec 058.** The optional features are add-on charts now. The packaged main chart went from 177,680 to 139,926 bytes, and CI keeps it under 166,608 (`hack/check-chart-size.sh`).
