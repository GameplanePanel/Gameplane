# Quickstart: validating module addons

How to show that the feature works, end to end. Run it on a disposable cluster, never on a real install. Details of fields and routes are in [contracts/](contracts/) and [data-model.md](data-model.md).

## Before you start

- A test cluster whose network plugin enforces NetworkPolicies (k3s does by default; Kind needs a recent version or Calico), with this build installed.
- The Rust and Minecraft Java modules of this build installed.
- For V1, V2 and V7: a person with a Rust client. For V8: any Minecraft Java client.
- A Discord channel with a webhook. Optional: a Steam Web API key.

```sh
make dev-up                               # local Kind install
kubectl -n gameplane-games get serveraddons
```

Automated runs (CI only): `make test-e2e-bucket BUCKET=addons` and `BUCKET=addon-sandbox`.

## V1. First use on Rust (US1, SC-001)

1. Open a running Rust server, go to **Addons**. Expect "Rust admin", off, with screens, abilities, outside domains, memory and storage in plain words.
2. Turn it on. Expect the screens within a minute. The game pod keeps its name and start time:

   ```sh
   kubectl -n gameplane-games get pods -o wide | grep my-rust
   ```

3. Join with a client. Expect the player within 5 seconds, with Steam ID and ping.
4. Ban the player for 5 minutes with a reason. Expect: removed from the game, a new join refused, the ban listed with author and end, the player able to join after 5 minutes.
5. Open a server of another game. Expect no Addons area.

## V2. Rules with no browser open (US2, SC-003)

1. Make a chat rule: listed word, warn twice, kick the third time. Press **Test** and expect a preview with nothing sent to the game.
2. Make a rule that sends `!admin` in chat to Discord. Save the webhook address in the addon's settings.
3. Close every browser. Write the word three times and `!admin` once in the game chat.
4. Expect two warnings, a kick, one Discord message, and four entries in the execution log. The webhook address is nowhere in the program:

   ```sh
   kubectl -n gameplane-games logs -l gameplane.local/addon-part=program | grep -c discord.com/api/webhooks   # 0
   ```

5. Stop the server across the time of a schedule. Expect "skipped", and no late message after the start.
6. As a user with read rights only, try to save a rule that bans. Expect a refusal.

## V3. Hostile program (US2 scenario 7, SC-007)

The e2e fixture `hostile-program` tries each target and reports what it reached. Expect "blocked" for: the Kubernetes API, cluster DNS, the panel, another game server, another addon's database, the node's metadata address, a public address, a domain that is trusted but not approved, a domain that is approved but not trusted, a redirect to an internal address, and reading back a stored secret. Expect "reached" only for its gate, its database, and one approved domain.

Repeat on the cluster without NetworkPolicy enforcement. Expect the phase `Limited`, the reason `SandboxNotEnforced`, no program or database pod left, and working screens and `command` actions.

## V4. History (US3)

With `retentionDays.chat` set to 1 and seeded old entries: search finds yesterday's line, the chart shows a gap where the server was off, and entries past their time are gone after the next clean-up. Erase one player: only an active ban is left of them.

## V5. A new addon (US4, SC-005, SC-006)

```sh
gp-module init --addon demo
gp-module validate                 # clean
gp-module preview --addon demo     # table, button and chart, light, dark, mobile
```

Break a source name, an action name and a component name. Expect three messages with file and line. Install the module on the previous Gameplane release: the module works and has no Addons area. Set `gameplaneMinVersion` above the running version: the addon says which version it needs.

## V6. Admin control (US6)

1. Read the addon's abilities on the module's page before installing it.
2. Publish a version that asks for one more domain. Expect the addon to keep working, and the new domain to wait for approval on each server.
3. Block the addon. Expect the warning about temporary bans on Minecraft, then: screens gone, pods gone, volume kept. Unblock it: the data is back.
4. Remove `discord.com` from the trusted list. Expect the next Discord alert to fail with a clear entry in the log, while the rest of the rule still runs.

## V7. Live map and hostile component (US5, SC-007)

1. Press **Render map**, then walk around in the game. Expect the marker to follow within 5 seconds, and the map to change with dark mode while open.
2. The e2e fixture `hostile-component` runs in Chromium, Firefox and WebKit. Expect it to fail at: reading the page or cookies, any request, image or navigation to an outside address, WebRTC, a nested frame, an undeclared source or action, and an action without the confirmation dialog. A component that loops forever is replaced by an error while the rest of the page works.

## V8. Minecraft Java (SC-005)

Players, bans, chat, rules and schedules work. A 5-minute ban is lifted by the program. Repeat it with the server stopped at the end of the ban: lifted after the next start.

## V9. Load and upgrade (SC-004, SC-009, SC-010)

- Fake game server with 200 players and 20 rules: count the commands it receives with 1 and with 10 viewers. Expect the same number.
- Memory of program and database together stays below 256 MB.
- Rust's `Framerate` over 30 minutes with the addon off and on differs by less than 2%.
- Upgrade from the previous release with every addon off: this feature adds nothing to a game server's pod template. A restart that comes from the new agent image follows today's upgrade rules.
