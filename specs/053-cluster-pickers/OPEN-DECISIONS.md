# Open decisions: cluster pickers with live data (spec 053)

Both decisions (OD-1 and OD-2) are settled by the maintainer on decision cards, 2026-12-21. Each is asked on a decision card; only the maintainer's answer settles one.

Settled by the maintainer's own words on 2026-12-21 (not by a card): every
existing cluster selection gets a dropdown with data from the cluster, "with
fall back to manual".

## OD-1: When can a name be typed by hand? (SETTLED: A, maintainer 2026-12-21)

- A. Always: every dropdown ends with "Type a name", and the text box shows directly when the list cannot be read, is empty or is slow. (Recommended: today any name can be typed, for example a Secret that GitOps creates later; this keeps that possible.)
- B. Only when the list cannot be read or is empty. Names that do not exist yet can no longer be set from the panel. Picking B amends FR-003, FR-004 and User Story 2.

**Settled (maintainer picked "Always, as the last list entry" on the decision card, 2026-12-21):** every dropdown ends with "Type a name"; the text box shows directly when the list cannot be read, is empty or is slow.

## OD-2: Where do the Secret names for module sources, theme sources and DNS come from? (SETTLED: C, maintainer 2026-12-21)

These Secrets live in Gameplane's control-plane namespace, which the panel API cannot read today. Kubernetes has no "names only" permission: the right to list Secrets includes their contents.

- A. The operator, which can already read them, shares the names only; the panel API gets no new Secret access. (Recommended)
- B. The panel API gets the right to list Secrets in that namespace. Simpler to build, but the web-facing service could then read every Secret there.
- C. These fields stay typed.

**Settled (maintainer picked "Keep these fields typed" on the decision card, 2026-12-21):** the Secret fields of module sources, theme sources and DNS secondaries keep their text box and are out of scope.
