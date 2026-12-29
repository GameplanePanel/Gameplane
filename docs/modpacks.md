# Modpacks

Gameplane can install a whole modpack on a server: you pick a pack and one of
its versions, and the server restarts on it. The version is pinned, so a later
restart never upgrades the pack by surprise. Steam Workshop collections are the
[exception](#workshop-collections-for-counter-strike-2).

This page is for people who run servers. Module authors find the template
fields in [Modpacks (`providers[].modpacks`)](module-authoring.md#modpacks-providersmodpacks).

## Which games support modpacks

| Module | Registries | How a pack is installed |
| --- | --- | --- |
| `minecraft-java` | Modrinth, CurseForge, FTB | The server pins one pack and its image installs it at start. This page describes this case. |
| `valheim` | Thunderstore | Not yet from the dashboard: the module declares Thunderstore packs, but the **Modpacks** tab is hidden for its BepInEx loader. Install the pack's mods one by one in the **Mods** tab. Turn on **Enable BepInEx mods** in the game configuration first. |
| `cs2` | Steam Workshop | The server gets the collection's ID and loads the collection when it starts. Read [Workshop collections for Counter-Strike 2](#workshop-collections-for-counter-strike-2). |

For Minecraft, the server must run Fabric, Forge, NeoForge or Quilt. The
**Modpacks** tab is hidden on other loaders, such as Vanilla or Paper. To use
packs there, first pick a modded version in **Settings → Version**.

A server has one active modpack at a time.

## API keys

| Registry | Key needed |
| --- | --- |
| Modrinth, FTB, Thunderstore | None |
| CurseForge, Steam Workshop | Yes. An administrator sets it in **Settings → Mod registries**. Until then the registry is not offered. |

Servers for Minecraft 1.16.5 and older use Java 8 images, which have no
CurseForge key of their own. For those, an administrator must also turn on
**Share the CurseForge key with game servers** on the same page. Mods on those
servers can then read the key, and it is not sent to servers on other clusters.
Read [Sharing the CurseForge key with game servers](security.md#sharing-the-curseforge-key-with-game-servers)
before you turn it on.

## Install a modpack

1. Open the server and select the **Modpacks** tab.
2. Pick a registry, then search or browse.
3. Select **Install…** on the pack.
4. Under **Choose a version**, pick a version. The newest one is preselected.
   Select **Continue**.
5. Leave **Back up first** ticked, then select **Install and restart**.

The **Active modpack** card then shows the pack, its version and its state:
**Backing up**, **Applying**, then **Applied**. **Applied** means the server
runs with the new pack setting. A large pack can still take several minutes to
download and start, so watch the **Logs** tab.

If the backup fails, the pack is not changed and the card shows
**Backup failed**. To use **Back up first**, you need backup access and a
destination you can use. See [Permissions](#permissions).

## Workshop collections for Counter-Strike 2

Steam keeps no older versions of a collection, so the picker offers one
version, **Latest**. The server loads what the collection holds each time it
starts, so unlike a Minecraft pack, a collection can change on a restart.

**Workshop Collection ID** in the game configuration sets the same value. While
it holds an ID, clear it before you install a collection in the **Modpacks**
tab, otherwise the install is refused.

## All loaders

By default the list shows packs for the server's current version and loader.
Turn on **All loaders** to see packs for other versions and loaders too.
A change of game version needs its own [permissions](#permissions).

When a pack version needs another game version, the picker shows
**Runs on …**, and installing also changes the server's version. Gameplane uses
the module's version list first. If the list has no match, it uses a
[custom version](custom-game-versions.md), marked **(custom)**.

> [!WARNING]
> When the game version changes too, the server switches version and restarts
> right away, before the backup has finished. Only the pack waits for the
> backup. Take a backup yourself first if the world matters.

## Change or downgrade the version

1. On the **Active modpack** card, select **Change version**.
2. Pick the version, then **Continue**.
3. Confirm with **Change version and restart**.

If the version is older than the current one, the button reads **Downgrade and
restart** and the dialog warns you. An older pack can break a world that was
already saved with newer mods. Keep the backup, because installing the newer
version again does not repair a damaged world.

### The card says "Not pinned"

The pack was set up before Gameplane pinned versions, and the installed version
could not be read. A restart may upgrade it. Select **Pick version** to pin
one.

## Files you must download yourself

Some CurseForge authors do not allow automatic downloads. The Modpacks tab then
lists the missing files, with a link to each download page:

1. Download each file in your browser.
2. Select **Open Files** and upload them to the `downloads/` folder.
3. Restart the server.

Gameplane can only read this list while the server runs. If the server is
stopped, start it first.

## Remove a modpack

Select **Remove** on the **Active modpack** card, then **Remove modpack**. The
server restarts without the pack.

| Deleted | Kept |
| --- | --- |
| Every file in the mods folder of the current version and loader, including mods you added by hand | The world, the configuration files and everything else on the data volume |
| | The mods volumes of other versions and loaders this server has used |

A world made with modded blocks or creatures can lose them when it is opened
without the mods. Back up first.

## Permissions

| To | You need |
| --- | --- |
| See the active pack | `server.view` and `content.view` |
| Search a registry for packs | `server.view` and `content.browse` |
| Install the first pack | Both views above, `content.packInstall` and `power.restart` |
| Replace or downgrade the active pack | Both views above, `content.packReplace` and `power.restart` |
| Remove a pack | `server.view`, `content.view`, `content.packRemove` and `power.restart`. The original provider can be gone. |
| Switch the game version too | Also `settings.version.view` and `settings.version.edit` for `version` |
| Back up first | Also `backups.view`, `backups.create` and permission to use the selected destination |

**All loaders** needs the version view. If the provider installs the pack
as individual downloads, you also need the actions for those downloads,
including `content.installUrl`. A provider that selects packs through the
game image can restrict installs to whole packs. A Block on a required
action prevents that change. See [per-server access](security.md#per-server-access).

## Set it in YAML

```yaml
spec:
  modpack:
    provider: modrinth        # modrinth, curseforge or ftb
    project: fabulously-optimized
    version: "<version ID>"   # the registry's version or file ID, not its name
    backupFirst: true
```

- `project` is the pack's slug on Modrinth and CurseForge, and its numeric ID on
  FTB.
- With `backupFirst`, the operator uses a labelled backup destination. If there
  is none, it installs without a backup and does not report an error.
- Deleting `spec.modpack` removes the pack and empties the mods folder, like
  **Remove** does.

Check the result with:

```sh
kubectl -n gameplane-games get gameserver <server> \
  -o jsonpath='{.status.conditions[?(@.type=="ModpackReady")]}'
```

## Troubleshooting

| What you see | What to do |
| --- | --- |
| No **Modpacks** tab | The game has no modpack registry, or the server runs a loader without packs. |
| CurseForge is missing | Set its key in **Settings → Mod registries**. If the tab says that packs for Minecraft 1.16.5 need the shared key, share it (see [API keys](#api-keys)). |
| "this modpack registry needs the CurseForge key to be shared…" | The version runs on Java 8. Share the key, or choose a pack for Minecraft 1.17 or newer. |
| "This server can't run any version of this pack." | The pack needs another version or loader. Turn on **All loaders**. |
| "a modpack change is already in progress; wait for it to finish" | Wait until the card leaves **Backing up**, **Applying** or **Removing**. |
| "no backup destination is configured for this server" | Add a backup destination, or untick **Back up first**. |
| The panel refuses a version change | Check both version permissions on this server or pick a pack for its current version. |
| The pack is **Applied** but the game does not start | Read the **Logs** tab. Usual causes are too little memory and files you must download yourself. |
