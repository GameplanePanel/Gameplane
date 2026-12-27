# Contract: the first six guides

Outlines, written against the spec 039 branch of 2026-12-26. The first task of each guide walks the real flow and fixes the step list. "New in the mock" is what the practice dashboard cannot do today.

## 1. `create-server`, "Create a server"

- **Page**: `create-a-server`. **Starts at**: Servers.
- **Steps**: open the wizard; pick Minecraft; pick a version; name and size; why requests equal limits (explain); choose how players reach it; read the review; create; watch it start; find the address players use.
- **New in the mock**: the start states; an address on the new server.

## 2. `backup-restore`, "Schedule backups and restore one"

- **Page**: `backups-recovery`. **Starts at**: the Backups tab of a sample server with a backup destination.
- **Steps**: add a schedule; what the kept copies mean (explain); take a backup now; watch it finish; open it; restore; `overwrites` notice and the safety backup; confirm; watch the states; check that the server runs again.
- **New in the mock**: new backups stay in the list; states of backup and restore; the safety backup appears.

## 3. `bring-world`, "Bring an existing world"

- **Page**: `backup-archives`. **Starts at**: the Backups tab of a stopped sample server.
- **Steps**: open the upload; use the sample `.zip`; watch the upload and the checks; read the warnings; where the files go when they share one top folder; the 30-minute limit (explain); `overwrites` notice; confirm; watch it finish.
- **New in the mock**: the whole upload route with progress, checks, confirmation and result; a sample file.

## 4. `install-modpack`, "Install a modpack"

- **Page**: `mods-modpacks`. **Starts at**: the Modpacks tab of a sample server with a mod loader.
- **Steps**: search; open a pack; pick a version that fits; why **Back up first** is on (explain); install and restart; watch the states; see the active pack; where to change or remove it (explain).
- **New in the mock**: sample packs with versions, install states, the active pack, the restart.

## 5. `tunnel`, "Reach a server through a tunnel"

- **Page**: `server-networking-tunnels`. **Starts at**: the network settings of a sample server.
- **Steps**: when a tunnel helps (explain); the relay you need first (`outside`, linked); turn the tunnel on; choose frp; address and port of the relay; the token (`made-up-secret`); map the game port; save; watch the address appear; give it to players.
- **New in the mock**: saved tunnel settings, the ready state and the address.

## 6. `give-access`, "Invite someone and give them access"

- **Page**: `user-administration`. **Starts at**: Users.
- **Steps**: open the invitation; name and email of a sample person; panel role against server access (explain); choose one server; choose what they may do; read the summary of effects; invite; where the setup link goes; change and remove the access again.
- **New in the mock**: invitations, access per server with its preview, and later changes. Spec 039 has part of it for one sample server.
