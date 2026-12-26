# Modpacks

Gameplane can install a whole modpack on a server: you pick a pack and one of
its versions, and the server restarts on it. The version is pinned, so a later
restart never upgrades the pack by surprise.

This page is for people who run servers. Module authors find the template
fields in [Modpacks (`providers[].modpacks`)](module-authoring.md#modpacks-providersmodpacks).

## Which games support modpacks

| Module | Registries | How a pack is installed |
| --- | --- | --- |
| `minecraft-java` | Modrinth, CurseForge, FTB | The server pins one pack and its image installs it at start. This page describes this case. |
| `valheim` | Thunderstore | Not yet from the dashboard: the module declares Thunderstore packs, but the **Modpacks** tab is hidden for its BepInEx loader. Install the pack's mods one by one in the **Mods** tab. Turn on **Enable BepInEx mods** in the game configuration first. |
| `cs2` | Steam Workshop | The tab lists Workshop collections, but they have no versions, so you cannot install one there. Enter the collection's ID as **Workshop Collection ID** in the game configuration instead. |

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
**Backup failed**. **Back up first** is only offered when the server's namespace
has a backup destination.

## All loaders

By default the list shows packs for the server's current version and loader.
Turn on **All loaders** to see packs for other versions and loaders too.
Installing a pack that changes the server's version needs `servers:write`; see
[Permissions](#permissions).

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
| See the active pack and browse packs | `servers:read`, or be the server's owner or a collaborator |
| Install, change or remove a pack, with or without a backup first | `servers:write`, or be the server's owner or a collaborator |
| Install a pack that also changes the server's version | `servers:write`. Being the owner or a collaborator is not enough. |

The built-in `operator` role has both permissions, and `viewer` only has
`servers:read`. See
[owners and collaborators](security.md#per-gameserver-access-owner--collaborators).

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
| "changing the server version needs permission to edit the server" | Ask someone with `servers:write` to install it, or pick a pack for the current version. |
| The pack is **Applied** but the game does not start | Read the **Logs** tab. Usual causes are too little memory and files you must download yourself. |
