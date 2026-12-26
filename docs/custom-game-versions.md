# Custom game versions

A module ships a list of game versions that were chosen and pinned by its
author. If the version you want is not in that list, you can type it. You choose
the version and the mod loader, and Gameplane picks a matching image.

Of the official modules, only `minecraft-java` accepts custom versions (from
module version 2.15.0). Module authors can allow it in their own templates: see
[Custom version](module-authoring.md#custom-version-speccustomversion).

## Create a server with a custom version

1. Start a new server and pick the Minecraft Java template.
2. In the **Version** step, select the **Custom version** card, after the listed
   versions.
3. Type the **Version**, for example `1.7.10` or `24w14a`.
4. Choose a **Loader**.
5. Finish the wizard. The review shows, for example, "1.7.10 · Forge (custom)".

Below the fields, the dashboard shows which image the server will use.

> [!NOTE]
> Gameplane does not check that the version exists, or that the loader supports
> it. If the combination is not real, the server fails to start and the reason
> is in the **Logs** tab.

## Change an existing server

1. Take a backup. Going back to an older game version can damage a world.
2. Open **Settings → Version** and select **Custom version**.
3. Enter the version and loader, then save. The server restarts.

To go back to a listed version, select it on the same page.

Installing a [modpack](modpacks.md#all-loaders) with **All loaders** turned on
can also set a custom version for you.

## Accepted Minecraft versions

| Kind | Examples |
| --- | --- |
| Release | `1.7.10`, `1.20.4`, `26.1` |
| Pre-release or release candidate | `1.20.5-pre1`, `1.20.5-rc1` |
| Snapshot | `24w14a`, `26.1-snapshot-1` |

Loaders: Vanilla, Paper, Purpur, Spigot, Bukkit, Forge, NeoForge, Fabric and
Quilt.

## How the image is chosen

The module maps ranges of versions to images. For `minecraft-java` the range
decides the Java version:

| Minecraft version | Java |
| --- | --- |
| Before 1.17 | 8 |
| 1.17 to 1.20.4 | 17 |
| 1.20.5 up to, but not including, 26 | 21 |
| 26 and newer | 25 |

Weekly snapshots such as `24w14a` have their own ranges: Java 8 before `21w19`,
Java 17 before `24w14`, and Java 21 from there on.

If the server has an image override (`spec.image`), the override wins.
**Settings → Version** then warns you and offers **Clear override**.

## Mods

Each custom version and loader gets its own mods volume of 5 GiB, except
Vanilla, which has none. Switching to another version does not delete it, so
your mods are still there when you switch back. The **Mods** tab only offers
files for the version and loader you typed.

## Set it in YAML

```yaml
spec:
  customVersion:
    version: "1.12.2"
    loader: forge
```

Remove `spec.version`: Kubernetes rejects a server that sets both. Quote the
version, or YAML reads a value such as `26.10` as a number.

The version can have at most 32 characters and the loader at most 40.

## Permissions

The panel checks listed and custom versions the same way. For a new server,
you need permission to create at that placement (`servers:create` or
`servers:write`) and to select the template (`templates:use` for that UID
or `templates:read` for the cluster).

To switch an existing server, you need `server.view`, `settings.version.view`
and `settings.version.edit` for the `version` field. A whole-server update
also needs `servers:write`. Check any [pack changes](modpacks.md#permissions)
before saving. A Block on the field view or edit prevents the switch.

## Troubleshooting

| What you see | What to do |
| --- | --- |
| No **Custom version** card | The template does not allow it. Update the module, or use a listed version. |
| "Not a version this template accepts. Use a release like 1.7.10." | Check the spelling against the table above. |
| "Pick a loader from the list." | Choose one of the offered loaders. |
| "No image of this template runs {version}." | The module has no image for this version. |
| "choose a catalog version or a custom version, not both" | Remove `spec.version` or `spec.customVersion`. |
| The server fails after a change with `kubectl`, with "version does not match the template's version pattern" | The version was not checked when it was saved. Correct `spec.customVersion`. |
| The server starts and stops again | Read the **Logs** tab. The version may not exist for that loader. |
