# Open decisions: module addons (spec 054)

Each decision is asked on a decision card; only the maintainer's answer settles one. OD-1 is settled; the spec is written on the recommended option of OD-2, which is open.

Settled by the maintainer's own words on 2026-12-22 (not by a card): each module adds its own extension; addons live in an addons part of the panel, per server; screens are built from shared components that follow Gameplane's design; an addon can bring its own component when nothing fits.

## OD-1: How do an addon's own custom components run in the dashboard? (SETTLED: A, maintainer 2026-12-22)

- A. In a sandboxed frame: isolated, given Gameplane's styles, and limited to what the addon declared. Shared components stay native. (Recommended: modules can come from any source an admin adds, and spec 044 OD-3 already chose this for app plugins.)
- B. Trusted, in the page. Blends in perfectly, but a bad or hacked module could act as any admin who opens the page. Picking B amends FR-014, FR-015, SC-007 and User Story 5.
- C. Official modules trusted in the page, all others in a frame. Two ways to build, test and secure. Amends the same items as B.

**Settled (maintainer picked "Sandboxed frame" on the decision card, 2026-12-22):** custom components run isolated in a sandboxed frame; shared components stay native.

## OD-2: What does an addon's round-the-clock work (rules, schedules, history)? (OPEN)

- A. Gameplane itself. The module only describes rules, schedules and history; no module code runs outside the browser. (Recommended: covers what rcon.io lists and most of RustAdmin, every game benefits, and there is no third-party program to secure.)
- B. A small program shipped by the addon, running beside the server. Any feature is possible, at the cost of more memory per server and more security work. Picking B amends FR-024 and the out-of-scope list, and adds requirements on limits, network access and updates of that program.
- C. A now, with addon programs as a separate later spec.
