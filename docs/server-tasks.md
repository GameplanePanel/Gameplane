# Everyday server tasks

Where to find the common tasks on a game server, and what each one changes.

## Who can do what

| You are | You can |
| --- | --- |
| Someone with `servers:read` | See the server, its logs, files and players |
| Someone with `servers:write` | Also control the server, change its files, players, mods and settings, and clone it |
| Someone with `servers:console` | Also use the **Console** tab |
| The server's owner | See and control the server and use its console, without any of these permissions. Also manage share links, wipe, transfer and delete it. |
| A collaborator | See and control the server and use its console |
| An administrator | Everything except managing share links of someone else's server |

The built-in `operator` role has all three permissions, and `viewer` only has
`servers:read`. Saving a server's **Settings** always needs `servers:write`, also
for the owner. The full rules are in
[owners and collaborators](security.md#per-gameserver-access-owner--collaborators).

## Console and quick actions

The **Console** tab sends commands to the game. It is missing when the game has no
console or when you may not use it.

**Start**, **Stop**, **Restart** and **Wake** are at the top of the server's
page. If the game's module offers its own commands, such as a broadcast, they
are buttons under **Quick actions** on the Overview tab.

## Read logs

The **Logs** tab follows the output live. You can filter lines, pick a level and
download the log.

- **Container output** shows the install and start of the game.
- **Game log** shows the game's own log file, if the module names one.
- **Earlier output** opens older lines, as far as they are still available.
  **Load older** goes further back.

If a server fails to start, read **Container output** first.

## Manage files

The **Files** tab lists the server's data volume. You can upload, download,
edit, rename and delete, and pack files into a ZIP.

- The editor opens files up to 2 MiB. Download larger ones.
- Uploads are limited by the Helm value `files.maxUploadSize` (20 GiB by
  default). For many or large files, use
  [SFTP](sftp.md).
- Deleting a file or folder is permanent. There is no recycle bin.

## Manage players

The **Players** tab shows who is online and lets you kick, ban and unban
players, and edit the whitelist. What you see depends on what the game supports.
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

A share link shows the server's status and address to someone without an
account.

1. Open **Settings → Share links** on the server and select **Create link**.
2. Choose when it expires: 15, 30, 60 or 90 days, **No expiry**, or a **Custom**
   date.
3. Optionally turn on **Allow starting the server**, so the person can wake it
   from [idle sleep](idle-sleep.md).
4. Copy the link. It is shown only once.

Only the server's owner can create or revoke links. What the page shows is
listed in [Share links](security.md#share-links).

## Clone a server

Open the server's actions menu and select **Clone server**. The copy gets the
same configuration in the same namespace, and you become its owner.

The world is not copied, and neither are the files and mods on the server's
volumes. A pinned [modpack](modpacks.md) and a list of mod IDs are part of the
configuration, so the copy installs those itself.

Cloning needs `servers:write`. If network capture was ever set up on the server,
it also needs `captures:manage`.

## Wipe the world

**Settings → Danger zone → Wipe world…** deletes everything on the data volume
and starts the server on a fresh world. Configuration in the panel and existing
backups are kept. For games that keep mods in a separate volume per version,
such as Minecraft Java, those volumes are kept too.

This cannot be undone. Take a backup first. Only the owner or an administrator
can do it.

## Transfer ownership

**Settings → Danger zone → Transfer…** gives the server to another user. Only the
owner or an administrator can do it. You pick the recipient from a list, which
needs `users:read`. An owner without that permission asks an administrator.
Afterwards you only keep the access that your roles give you, or that you have as
a collaborator.

## Delete a server

**Settings → Danger zone → Delete** removes the server and its volumes, but not
its backups. Only the owner or an administrator can do it. What happens to the disk behind it depends on the reclaim policy of its storage
class. To bring a server back from a backup, see
[Restore a deleted server](disaster-recovery.md#restore-a-deleted-server-or-a-lost-volume).
