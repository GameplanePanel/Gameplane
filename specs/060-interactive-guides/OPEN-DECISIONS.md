# Open decisions: Interactive guides on the docs website (spec 060)

Each decision is asked on a decision card; only the maintainer's answer settles one.

## OD-1: What does the reader click in? (OPEN)

- A. The real dashboard, as in the website's demo, with a step panel added. (Recommended: guides look exactly like the product, and a dashboard change shows up in them without redrawing anything. The cost is work in the Gameplane repository as well as on the website, and a heavier load when a guide starts.)
- B. Simplified screens drawn for each guide inside the docs page. Light, and only the website changes, but every dashboard change means redrawing them by hand, and nothing notices when they are out of date.

Affects FR-001, FR-006, FR-007, FR-018 and FR-026 to FR-028, and the assumption about starting after spec 039.

## OD-2: Which guides come first? (OPEN)

- A. Six: create a server, schedule and restore backups, bring an existing world, install a modpack, reach a server through a tunnel, invite someone and give them access. (Recommended: the most common task plus the five where text falls short most.)
- B. Three: create a server, schedule and restore backups, reach a server through a tunnel. Sooner done; the others follow if these prove useful.
- C. Ten: the six, plus SSO group role rules, themes, uploading a module and custom game versions. Covers more, with more to imitate and keep up to date.

Affects FR-024, SC-003 and the out-of-scope list.
