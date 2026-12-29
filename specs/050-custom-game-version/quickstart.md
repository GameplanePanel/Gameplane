# Quickstart: validate spec 050 on the test cluster

Prerequisites: the test cluster (never valgul's real install) running the implementation build; minecraft-java module 2.15.0 published (republish-modules or release); an admin login.

1. **Create on a custom release.** New Server → Minecraft (Java) → Version → Custom version, type `1.12.2`, loader Forge. Expect "Runs on java8-multiarch". Create. Expect the pod image `itzg/minecraft-server:java8-multiarch`, env `TYPE=FORGE`, `VERSION=1.12.2`, PVC `<server>-cmods-1-12-2-forge`, and the Forge 1.12.2 server log reaching "Done".
2. **Bad input.** Type `1.7.10b`: inline error, Create disabled. `kubectl patch` the GameServer to `customVersion: {version: "1.7.10b", loader: forge}`: the server shows the "does not match the template's version pattern" condition.
3. **Mods tab.** On the server from step 1, browse Modrinth/CurseForge: results are filtered to Forge + 1.12.2; install one mod; it lands on the `cmods-` volume.
4. **Switch and back.** Settings → Version → pick a catalog entry (e.g. 1.21.4 · Paper), save, wait for restart; switch back to Custom 1.12.2 Forge: the mod from step 3 is still there.
5. **Snapshot.** Switch to `24w14a` Vanilla: "Runs on java21"; the server boots that snapshot. `26.1-snapshot-1` Vanilla: "Runs on java25".
6. **Modpack.** Modpacks → All loaders, pick a pack whose version no catalog entry can run but the custom rule accepts: the row names a custom version; installing it sets `spec.customVersion` and the server restarts on it.
7. **Permission.** As a user with only an owner grant (no servers:write), try step 4: refused as for catalog switches today.
