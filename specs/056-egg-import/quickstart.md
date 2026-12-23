# Quickstart: validating the egg import

How to show that the feature works, end to end. Run it on a disposable cluster, never on a real install. Fields and routes are in [contracts/](contracts/), states in [data-model.md](data-model.md).

## Before you start

- A cluster whose network plugin enforces NetworkPolicies, with this build and default security settings. At least 60 GB free for Steam games.
- The egg files of the [sample](research.md#r17-the-sample), and game clients for the games you try.

```sh
make dev-up
kubectl -n gameplane-games get gameservers
```

Automated runs (CI only): `make test-e2e-bucket BUCKET=egg-import`; the sample with the `egg-sample` workflow.

## V1. Import and play (US1, US2, SC-001)

1. Modules, **Import egg**, choose the Paper egg. Expect name, author, images, start command, settings, the whole script and the report.
2. Enter port 25565 TCP, accept the suggestions, confirm. Expect the module in the catalog, marked "imported", in under 3 minutes from step 1.
3. Create a server. Expect the Minecraft licence question; without it, no server.
4. Expect "Installing" with live output, then "Starting", then "Running" only after the console printed `)! For help, type`.
5. Join, type `list` in the console, stop. Expect "Saving" lines and a stop well before the grace time ends.

## V2. The script never runs twice (SC-005)

Restart, sleep and wake, move to another node, update the template, back up and restore. After each:

```sh
kubectl -n gameplane-games get gameserver my-paper -o jsonpath='{.status.install.finishedAt}'   # unchanged
```

Then change the version setting. Expect "takes effect after a reinstall". Reinstall with a backup. Expect a new time, the world still there, an audit entry.

## V3. User text stays text (FR-019)

Set the message of the day to `a"; touch pwned; $(touch pwned2) {{SERVER_PORT}}` and start. Expect exactly that text in `server.properties`, and no file named `pwned` or `pwned2`. Do the same with the server name of the Valheim egg.

## V4. Own lines survive (SC-007)

Add a comment and change `view-distance` in `server.properties`. Restart 10 times. Expect both unchanged and `server-port` right.

## V5. Hostile egg (US4, SC-006)

Import the fixture `hostile-egg`. Its script tries the Kubernetes API, the panel, another server, the node's metadata address, private addresses, root, and files outside its folder. Expect "blocked" for each in its output. Its second part fills the disk: expect `StorageFull` and other servers unaffected. Its third part never ends: expect `TimeLimit` with a limit of 5 minutes.

Give the wizard a link to `https://127.0.0.1/egg.json` and one that redirects to a private address. Expect a refusal for both.

## V6. Failures that say why (US2, SC-003)

- `empty-egg` ends with 0 and downloads nothing: `NothingInstalled`, output visible, game not started, no second attempt.
- `root-egg` installs a package that is nowhere: a warning in the report before the import, then `NeedsRoot`.
- Turn `podSecurity.enforceRestricted` off and retry: it installs, and the files belong to the server's user.
- An egg with an image that does not exist: the import is refused.
- An egg whose ready text never comes: "Running", not confirmed, expected text shown, no restart.

## V7. Same result on the command line (FR-007)

```sh
gp-module import-egg egg-paper.json --port 25565/tcp --out paper
diff paper/template.yaml <(gp-module import-egg egg-paper.json --port 25565/tcp --json | jq -r .template)
```

Expect no difference, and none to the template of the panel's import with the same answers.

## V8. Update (US5)

Edit the template's memory and one description. Import a newer egg that changes the same description, a default and the script. Expect the memory kept, the default taken, the description as a conflict that must be answered, running servers untouched, and "reinstall available" on them. Export the module and install it on a second panel.

## V9. Other installations (FR-034, FR-035)

Repeat V1 on a registered cluster and on a standalone panel. Create a server from an official module before and after the upgrade: same pod specification.

## V10. The sample (SC-002, SC-004)

Run all 30 on a default panel. Note for each: installed, ready, joined, or the reason shown. At least 25 joined; none without a report; no part of an egg missing from its report.

## V11. People who know Pterodactyl (SC-008)

Give five people who know Pterodactyl but not Gameplane an egg file and a login, and no help. At least four import it and join the server.
