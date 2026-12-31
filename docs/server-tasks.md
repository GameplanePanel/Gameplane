# Everyday server tasks

Where to find the common tasks on a game server, and what each one changes.

## Who can do what

Every task below requires `server.view`. Check the **Access** tab on the
server you intend to change. A direct grant, an inherited role, ownership or
a fleet permission can give you access. A Block on a required action overrides
those grants on that server. Old collaborator entries no longer grant access.

| Task | What to check |
| --- | --- |
| Open the server | `server.view` on this server |
| Start, stop, restart or wake | The corresponding `power.start`, `power.stop`, `power.restart` or `power.wake` action |
| Send console input | `console.send` and `logs.live` |
| Use a quick action | Full console access to a verified installed Module or the reviewed `actions.run` grant for that control and its prerequisites |
| Edit settings | View and edit access for each field you change |
| Transfer, wipe or delete | `server.view` and either ownership or primary panel administrator authority |

A server Administrator role alone does not let you transfer, wipe or
delete the server. See [per-server access](security.md#per-server-access)
and the [upgrade procedure](upgrades/per-server-access.md) for existing installations.

## Console and quick actions

The **Console** tab sends commands to the game. It is missing when the game has no
console or when you may not use it.

**Start**, **Stop**, **Restart** and **Wake** are at the top of the server's
page when available. On **Overview**, open **Quick actions** to see which
controls you can use.

With full console access, you can run all valid actions from a verified
installed Module. Check the game's current player ID or connection number
before using a shortcut. RCON replies can include player IDs and ban
details. A PTY excerpt can include other activity. Check the live
**Console** for delayed output.

To share one eligible button, ask a primary panel administrator to publish
it in **Users → Server Role Library → Game Template Roles**.
Select the reviewed permission on a custom role or for a server member.
Include `server.view` and the required views and effects. A delegated
action grants no console access.

Kick and Ban still check a fresh roster on the **Players** tab and when
delegated individually. Primary panel admins can also run classified
actions on verified installations without an interactive console. See the
[quick action rules](module-authoring.md#actions).

## Read logs

The **Logs** tab follows new output with `logs.live`. With live access
alone, you start at the end of the log, even on reconnect. Earlier output
requires `logs.history`. Downloading a log requires `logs.download`.

- **Container output** shows the install and start of the game.
- **Game log** shows the game's own log file, if the module names one.
- **Earlier output** opens older lines, as far as they are still available.
  **Load older** goes further back.

If a server fails to start, read **Container output** first.

## Manage files

The **Files** tab shows the paths you can list. Check each source and
destination before a move or ZIP operation. Uploads need permission to write
the file and to create any missing directories. A file grant does not give
you `sftp.connect`.

- The editor opens files up to 2 MiB. Download larger ones.
- Uploads are limited by the Helm value `files.maxUploadSize` (20 GiB by
  default). For many or large files, use
  [SFTP](sftp.md).
- Deleting a file or folder is permanent. There is no recycle bin.

## Manage players

The **Players** tab shows the roster fields you can read. Kick, Ban and
Unban have separate permissions. Kick and Ban require a fresh check of
the target on a supported game. Whitelist changes need their own grant.
A reason for a kick or ban can have up to 256 characters. The game gets at most
256 bytes of it, so a long reason with accents or emoji is cut shorter.

## Install and update mods

On the **Mods** tab, select **Install mod**. Depending on the game you can
search a registry, enter a URL or upload a file. **Check updates** finds newer
versions, and **Update all** installs them. Changes take effect at the next
restart.

- For whole packs, see [modpacks](modpacks.md).
- Some registries need an API key. An administrator sets it in
  **Settings → Mod registries**.
- Files marked **unmanaged** were placed outside the panel, for example with
  SFTP. They are never checked for updates.

## Share a status link

A share link can show the server's status to someone without an account.
The owner's current permissions determine which details are visible.

1. Open **Settings → Share links** on the server and select **Create link**.
2. Choose when it expires: 15, 30, 60 or 90 days, **No expiry**, or a **Custom**
   date.
3. Optionally turn on **Allow starting the server**, so the person can wake it
   from [idle sleep](idle-sleep.md).
4. Copy the link. It is shown only once.

Only the owner can manage these links. A Block on `server.view` makes
them unavailable. Waking needs the owner's `power.wake` and a view of the
stop setting. A manual stop prevents the wake. Transferring ownership
invalidates the old links. See [Share links](security.md#share-links).

## Choose the storage of a server

In the New Server wizard, the **Configure** step has a **Storage class**
dropdown with the storage classes of the chosen cluster, for example `ssd` and
`hdd`. **Default** is preselected: the server then gets the class its template
names, else the class set for the installation, else the cluster's default.
Choosing a class needs `servers:write`.

**Type a name** accepts a class that is not in the list. The server waits until
that class exists. If the cluster does not give the list, the dropdown is a text
box. For a registered cluster, see
[the optional permission](gateway-install.md#remote-inventory-permissions).

**Settings → Resources** shows the class the data is on. It cannot be changed
there, because Kubernetes cannot move a volume to another class.

### Move a server to other storage

This needs a backup that is kept in a backup repository. A volume snapshot
cannot be downloaded.

1. Stop the server and create a backup.
2. Open the finished backup and download it as `.tar.gz`.
3. Create a new server with the same template and version, on the storage you want.
4. On the new server's **Backups** tab, choose **Upload backup**, pick the file
   and confirm the restore.
5. Check the new server, then delete the old one.

## Clone a server

Open the server's actions menu and select **Clone server**. Review the
configuration for the new server. The copy stays in the same namespace
and you become its owner. It starts with capture and node diagnostics off.

The world is not copied, and neither are the files and mods on the server's
volumes. A pinned [modpack](modpacks.md) and a list of mod IDs are part of the
configuration, so the copy installs those itself.

You must be able to see the settings being copied and have ownership,
primary panel administration or `servers:write` on the source. You also
need [creation and template permissions](custom-game-versions.md#permissions)
at the destination. The panel checks any copied content, security fields,
snapshot source and backup policy there. It rejects an unauthorized copy
before creating the server.

## Wipe the world

**Settings → Danger zone → Wipe world…** deletes everything on the data volume
and starts the server on a fresh world. Configuration in the panel and existing
backups are kept. For games that keep mods in a separate volume per version,
such as Minecraft Java, those volumes are kept too.

This cannot be undone. Take a backup first. You need the owner or primary
panel administrator access described [above](#who-can-do-what).

## Transfer ownership

**Settings → Danger zone → Transfer…** gives the server to an active account.
Check [who can transfer a server](#who-can-do-what). With `users:list` or
`users:read`, select a recipient from the directory. With just `users:lookup`,
look up the exact username. Without directory or lookup access, enter the
recipient's numeric user ID. Verify the recipient before confirming.

After the transfer, only your independent grants remain. Review those
first if you still need access.

## Delete a server

**Settings → Danger zone → Delete** removes the server. Check
[who can delete it](#who-can-do-what) and confirm you have a usable backup.
The backups are retained. The storage class reclaim policy determines what
happens to the disk behind a deleted volume. See
[Restore a deleted server](disaster-recovery.md#restore-a-deleted-server-or-a-lost-volume).
