# Open decisions: Interactive guides on the docs website (spec 060)

Each decision is asked on a decision card; only the maintainer's answer settles one. All are settled; no decision is open.

## OD-1: What does the reader click in? (SETTLED: A, maintainer 2026-12-26)

- A. The real dashboard, as in the website's demo, with step instructions added. (Recommended: guides look exactly like the product, and a dashboard change shows up in them without redrawing anything. The cost is work in the Gameplane repository as well as on the website, and a heavier load when a guide starts.)
- B. Simplified screens drawn for each guide inside the docs page. Light, and only the website changes, but every dashboard change means redrawing them by hand, and nothing notices when they are out of date.

**Settled** (maintainer, 2026-12-26): "Iframe to it with overlay to say what to do directly on the right page". Recorded as: the demo dashboard in a frame inside the docs page about the task, opened on the right dashboard screen, with the instructions as an overlay on it.

Affects FR-001, FR-006, FR-007, FR-008, FR-016, FR-018 and FR-026 to FR-028, and the assumption about starting after spec 039.

## OD-2: Which guides come first? (SETTLED: A, maintainer 2026-12-26)

- A. Six: create a server, schedule and restore backups, bring an existing world, install a modpack, reach a server through a tunnel, invite someone and give them access. (Recommended: the most common task plus the five where text falls short most.)
- B. Three: create a server, schedule and restore backups, reach a server through a tunnel. Sooner done; the others follow if these prove useful.
- C. Ten: the six, plus SSO group role rules, themes, uploading a module and custom game versions. Covers more, with more to imitate and keep up to date.

**Settled** (maintainer picked "Six guides" on the decision card, 2026-12-26): the six guides of FR-024, delivered one at a time.

Affects FR-024, SC-003 and the out-of-scope list.
