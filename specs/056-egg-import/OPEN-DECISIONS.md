# Open decisions: Pterodactyl egg import (spec 056)

Each decision is asked on a decision card; only the maintainer's answer settles one. All are settled; no decision is open.

## OD-1: Which rights does an egg's install script get inside its container? (SETTLED: A, maintainer 2026-12-23)

Pterodactyl runs install scripts as administrator (root) inside their own container, and some of them install packages that way. Gameplane's default security settings (`podSecurity.enforceRestricted=true`) refuse root containers next to game servers.

- A. Never root by default. Scripts run as a normal user. Where an admin has already turned the restricted setting off for the panel, the script runs as root. The report warns when a script looks like it needs root. (Recommended: no new hole in the default setup. The cost is that some eggs fail to install on a default panel.)
- B. Root for the install step only, in a separate locked-down place, on every panel. Most eggs work, but scripts from strangers run as root in the cluster by default, and the server's storage must be reachable from that place.
- C. Never root, on any panel. Simplest and strictest; the eggs that need root never work.

**Settled (maintainer picked "Only if admin relaxed security" on the decision card, 2026-12-23):** a normal user by default; root only where an admin turned the restricted setting off for the panel.

Affects FR-028 and SC-002. How many sample eggs need root is measured in the plan; if A cannot reach SC-002 on a default panel, the plan comes back with the number.

## OD-2: Can admins browse the public egg library inside Gameplane? (SETTLED: A, maintainer 2026-12-23)

- A. File, pasted text or link first; browsing the library is a later step. (Recommended: smaller, no dependency on a third party's site, and importing one downloaded file is already quick.)
- B. Browse and search the library in the import window from the start. Easiest for the user. Gameplane then depends on that site's structure and contacts it, only when an admin opens the list.

**Settled (maintainer picked "Later: file, paste or link first" on the decision card, 2026-12-23):** no browsing in this spec.

Affects FR-002 and the out-of-scope list.

## OD-3: Does this feature also move existing Pterodactyl servers? (SETTLED: A, maintainer 2026-12-23)

- A. No, templates only, plus a guide on moving files by SFTP. (Recommended: it is what was asked, and moving servers deserves its own spec.)
- B. Also one server at a time: after the import, connect to a Pterodactyl panel, copy that server's files and settings into a new Gameplane server.

**Settled (maintainer picked "No, templates only" on the decision card, 2026-12-23):** no server is moved by this feature; the guide explains moving files by SFTP.

Affects the out-of-scope list and FR-037.

## OD-4: Does Gameplane publish an install image for eggs whose own image lacks tools? (SETTLED: A, maintainer 2026-12-23)

This is the number OD-1 asked the plan to bring back. 85 of 253 public game eggs call a package manager in their install script, which needs root. For 32 of them the packages are already in their image. The other 53 (21%) ask for something missing ([research R3 and R5](research.md#r5-packages-without-root-od-4)).

- A. One extra image, `egg-installer`, with the packages scripts ask for most. It is used only when an egg's own image lacks something, and the report says so. About 4% of the public game eggs still need root. (Recommended: keeps OD-1 and makes 25 of 30 reachable. The cost is one more image to build, scan and update.)
- B. Only the egg's own image. Nothing new to maintain. At least 5 of the 30 sample eggs cannot install on a default panel, so every other one would have to work.

**Settled (maintainer picked "Yes, add one install image" on the decision card, 2026-12-23):** Gameplane publishes `egg-installer`.

Affects FR-014, FR-028 and SC-002.
