# SFTP access to game server files

Gameplane can serve the files of your game servers over SFTP, so you can use
FileZilla, WinSCP or the `sftp` command to upload worlds and mods, and download
backups. SFTP is off by default. It is an optional component, like the MCP
server and the audit syslog bridge.

Every login and every file operation goes through the Gameplane API as the
signed-in user. The SFTP pod keeps no game data. Permissions, ownership and
the audit log work the same as in the Files tab, so a user can only reach
what they could already reach in the dashboard.

## Turn it on

These examples use the same checkout that installed the release.
`--reuse-values` keeps its image registry and tag. When upgrading the checkout,
supply the [new build's tag](install.md#install-from-a-source-checkout).
Enable SFTP with Helm:

```sh
helm upgrade gameplane charts/gameplane --reuse-values \
  --set sftp.enabled=true
```

By default the endpoint is a `ClusterIP` Service on port `2222`, which only
reaches the cluster from inside. To accept connections from your network, pick
an exposure:

| Value | Use it when |
| --- | --- |
| `sftp.serviceType: LoadBalancer` | Your cloud or load balancer gives the Service an address. Set `sftp.loadBalancerIP` to request one. |
| `sftp.serviceType: NodePort` | Clients can reach a node address. Set `sftp.nodePort` (30000-32767) to fix the port. |
| `sftp.publicAddress` | Set this to the address users should type, for example `files.example.com:2222`. The profile page shows it. |

Other values:

- `sftp.port` (default `2222`): the port the SFTP server listens on.
- `sftp.idleTimeout` (default `15m`): an idle SFTP session is closed after this.
- `sftp.maxSessionsPerUser` (default `4`) and `sftp.maxTransfersPerUser` (default `8`).
- `sftp.maxPreAuthPerIP` (default `8`): connections one address may have open
  while logging in; more are closed at once. Raise it if many users reach the
  pod from one address, for example behind a load balancer that hides client
  addresses.
- Metrics: with `serviceMonitors.enabled=true` the chart adds a
  `gameplane-sftp-metrics` Service (port 9102, in-cluster only) and a
  ServiceMonitor. Without it the SFTP pod serves no metrics outside the pod.
- `files.maxUploadSize` (default `20Gi`): the largest single file one upload can
  send, through SFTP and the dashboard. It accepts Kubernetes quantities
  (`Ki`, `Mi`, `Gi`, `Ti`, `K`, `M`, `G`, `T`) or a plain byte count. Uploads
  stream to the game's storage, and the agent refuses a file that would not fit
  in the free space while leaving 64 MiB free (a best-effort safeguard; see
  [security](security.md)).

The chart also creates a Secret named `gameplane-sftp-host-key` with the SSH
host key. It is created once and kept when you uninstall, so clients do not
see a changed key after an upgrade. To bring your own key, set
`sftp.hostKeySecret` to a Secret with a `host_key` entry in PEM format.
The service token the SFTP pod uses to talk to the API works the same way: the
chart creates `gameplane-sftp-service-token` once, unless `sftp.serviceTokenSecret`
names a Secret of yours. With Argo CD or `helm template`, make both Secrets
yourself, as described in [Argo CD and offline renders](#argo-cd-and-offline-renders).

Check that the pod is running:

```sh
kubectl -n gameplane-system get deploy gameplane-sftp
```

With `sftp.enabled` false (the default), the chart creates none of the SFTP
objects, and the profile page has no SFTP section.

### Argo CD and offline renders

Argo CD and `helm template` cannot look up the Secrets already in the cluster,
so the chart would generate a new host key and a new service token on every
render. Each sync would then change the host key clients have pinned, and
logins would fail because the API and the SFTP pod hold different tokens. Create
both Secrets once, in the release namespace, before you turn SFTP on:

```sh
umask 077
ssh-keygen -t ed25519 -N '' -C gameplane-sftp -f sftp_host_key
printf 'gpsftps_%s' "$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n')" > sftp_token
kubectl -n gameplane-system create secret generic sftp-host-key-v1 \
  --from-file=host_key=sftp_host_key
kubectl -n gameplane-system create secret generic sftp-service-token-v1 \
  --from-file=token=sftp_token
rm sftp_host_key sftp_host_key.pub sftp_token
```

Then name them in the values:

```yaml
sftp:
  enabled: true
  hostKeySecret: sftp-host-key-v1
  serviceTokenSecret: sftp-service-token-v1
```

The token must be `gpsftps_` followed by exactly 43 characters, with no newline
at the end; the API ignores any other value and logs
`seed sftp service token`. To move an existing install without changing its host
key, copy the `host_key` value of `gameplane-sftp-host-key` into your Secret
instead of making a new key.

To replace either value, create a Secret with a new name and change the
reference. That restarts the pods that read it.

## Set up your credentials

Each user manages their own SFTP access in the dashboard, under **Settings,
SFTP**. SSO users do too: there is no separate SFTP account to create. The page
shows:

- the address and port,
- the two username forms (below),
- the host key fingerprint, so you can check the server you connect to,
- your SSH public keys,
- whether you have a generated password.

**SSH keys.** Click **Add key** and paste one public key (one line, starting
with `ssh-ed25519`, `ecdsa-sha2-` or `ssh-rsa`). Keys must be ed25519, ECDSA
(nistp256, nistp384 or nistp521) or RSA with at least 3072 bits. You can keep up
to 20 keys. A key cannot be added to two accounts. Removing a key closes any
session that used it.

**Generated password.** Click **Generate password**, choose a length from 20 to
40, and copy it. The password is shown once. Gameplane stores only a hash, so
it cannot be shown again. The password does not expire.

You have one password at a time. **Regenerate** replaces it, and the old one
stops working at the next login. **Revoke** removes it and closes the sessions
that used it.

The dashboard login password is never accepted by SFTP.

## Connect

Use the address and port from the profile page. Use one of your usernames
(see the next section) and either your key or your generated password.

**`sftp` command:**

```sh
sftp -P 2222 alice@files.example.com
sftp -P 2222 -i ~/.ssh/id_ed25519 alice@files.example.com
```

**FileZilla:** protocol **SFTP - SSH File Transfer Protocol**, host, port,
username, and either the password or a key file (Edit, Settings, SFTP, Add key
file).

**WinSCP:** file protocol **SFTP**, host, port and username. Enter the password,
or choose a private key under **Advanced, Authentication**.

The first time you connect, the client asks you to accept the host key.
Compare the fingerprint it shows with the one on your profile page. They must
match exactly, and it is in the `SHA256:` form. If they differ, do not log in:
someone else may be answering on that address, or the endpoint was rebuilt
with a new key.

WinSCP and FileZilla upload to a temporary `*.filepart` name and rename the
file when it is complete. That works.

If the connection drops during an upload, nothing is saved and an existing
file keeps its old content. Stopping an upload with Ctrl-C in the OpenSSH
`sftp` command is different: the client closes the file normally, and the
server cannot tell that from a finished upload, so the part already sent is
saved. Send the file again with `put`.

## Usernames and what you see

The username chooses where the session starts.

- `alice` opens the root of the cluster endpoint. Servers in the default games
  namespace appear as folders at the top, and servers in other namespaces
  appear under `_namespaces/<namespace>/`. Example: `_namespaces/events/lobby`.
- `alice+survival` opens straight in the files of the server `survival` in the
  default games namespace.
- `alice+events/lobby` opens straight in the files of `lobby` in the namespace
  `events`.

Both forms use the same password or key and the same permission checks. You
only see the servers you can read.

`alice` stands for your panel username, shown on the profile page. An account
created through SSO is usually named by its email address, for example
`alice@example.com`. OpenSSH splits the host at the last `@`, so
`sftp -P 2222 alice@example.com@sftp.example.com` and
`sftp -P 2222 alice@example.com+survival@sftp.example.com` work as written.
A username that itself contains `+` cannot be used over SFTP, because `+`
starts the server part.

Your SFTP username, shown under **Settings, SFTP**, is your display name by
default, so SSO users do not have to type their email address: `alice` and
`alice+survival` work. If another account already has that name, or it has a
space, `/` or `+`, your SFTP username is your panel username instead. You can
choose another SFTP username on the same page, or reset it to the default. Your
panel username always keeps working too.

Permissions:

- Reading needs `servers:read` on the server, or the usual ownership or
  collaborator access.
- Writing, renaming and deleting need `servers:write`, or ownership or
  collaborator access, the same as in the Files tab.
- The root and the server folders are read-only over SFTP. You create, rename
  and delete files inside a server, not the server folder itself.
- Dotfiles such as `.env` are listed and can be read, written, renamed and
  deleted like any other file. Gameplane's own files are hidden and refused:
  names starting with `.gameplane` (for example `.gameplane-mods.json`) and the
  temporary names of writes in progress. The Files tab shows the same.
- An SFTP session has no shell, no commands and no port forwarding. It only
  moves files.

### Owners and chown

`ls -l` shows each entry's numeric owner and group. Files and folders you
create over SFTP or in the Files tab belong to the agent (uid 643143, shown as
`gameplane`; agents before this version used 65532) and to the game's
filesystem group (the template's `fsGroup`), with group write, so the game
server can change, rename and delete them. You do not need `chown` after an
upload.

Where `chown` works (see below), the agent also hands entries over by itself
each time the server or its file access starts: everything an agent owns
(uid 65532 or 643143) goes to the game's uid, and agent groups go to the
game's group. When you change the server's user, the next start also moves
the files of the old user to the new one. Under Restricted admission this
cannot happen; each start of file access while the server is stopped gives
the game's filesystem group read and write on every entry instead, on volumes
where Kubernetes applies `fsGroup` (not `hostPath` volumes).

`chown` and `chgrp` work when the game pod is not under Restricted admission
(`podSecurity.enforceRestricted=false`) and the template sets the game's
`runAsUser`. They need `servers:write`, change one entry at a time (use
`chown` per file or folder; OpenSSH has no recursive `chown`), and accept only
the game's uid and gid, the `fsGroup` and the agent's own ids. Any other owner,
root included, is refused with "Permission denied". Under Restricted admission
they fail with "Bad message".

A login that is refused for any reason (wrong password, revoked key, no access
to the server in the username, a disabled account) gets the same generic
refusal from the SFTP server. The client shows only a failed login. This is on
purpose, so a refusal does not reveal which servers exist.

### What works like OpenSSH

The endpoint behaves like OpenSSH's `sftp-server`, so common clients and sync
tools work without special settings.

Commands that work in `sftp`:

- `chmod` (up to `0777`), `put -p` and `get -p` (times), and truncate. They are
  applied. `chown` and `chgrp` work as described above.
- `df` shows the free space of the server's volume. Folders above a server
  answer a fixed read-only record.
- `cp` copies a file on the server (it is read and written through the API as
  one atomic write).
- `cd ~` goes to `/`. `ls -l` shows `root` for uid 0 and `gameplane` for the
  agent (643143, and 65532 from earlier versions).
  Other ids stay numeric.
- `ln -s` makes a symbolic link, `ln` makes a hard link (same server only), and
  `readlink` shows a link's target. `stat` follows links and `lstat` does not.
- Append mode, writes in any order, overwriting a file in place, reading a file
  while it is open for writing, and truncating an open file all work. The file
  is replaced atomically when the handle closes. If the connection drops, the
  old file stays. A file opened and closed without a write is left untouched.
- `fsync` is accepted, and `rename` replaces an existing target like
  `posix-rename`.

Extensions answered: `fstatvfs@openssh.com`, `statvfs@openssh.com`,
`fsync@openssh.com`, `lsetstat@openssh.com`, `limits@openssh.com`,
`expand-path@openssh.com`, `copy-data`, `home-directory`,
`users-groups-by-id@openssh.com`, `posix-rename@openssh.com` and
`hardlink@openssh.com`.

Links stay inside the server's folder. `ln -s` with an absolute target takes it
as an SFTP path: it must be in the same server, and the link is stored relative
to its own folder, so the game reads it the same way. A relative target may not
climb above the server folder. Links made in other ways (by the game, for
example) are resolved inside the server folder like a chroot when you follow
them over SFTP. The mode and size of a server's own folder can't be changed,
because it is the game's data root; its times can.

What does not work:

- Setuid, setgid and sticky bits cannot be set.
- `chmod` and `touch` on files owned by the game's user fail with "Permission
  denied", because the agent is not root.
- A link that points outside the server folder can be created, but it resolves
  inside the folder.
- There is no recursive `rm`. SFTP has none, so clients delete file by file, as
  with OpenSSH.
- A request the server cannot accept (for example a bad attribute or a file over
  `files.maxUploadSize`) answers "Bad message" or "file too large". Refusals of
  dotfile or path escapes stay "Permission denied".
- Kernels older than 5.6 refuse any path that goes through a link.

### Listing cache

Each SFTP connection remembers the folders it listed, so commands that list a
folder and then work on every file in it, such as `rm *`, make one API call
per file instead of three while the listing is cached. For 5 seconds after a listing, `stat` answers from
it, so a change made by another client or in the dashboard can show up to
5 seconds late. `rm` uses a listed entry for up to 2 minutes to tell a file
from a folder, but the delete itself only removes a file, so if another client
put a folder in place of a listed file, `rm` fails and the folder stays.
`rmdir` likewise only removes an empty folder. Changes made through the same
connection are never answered from the cache. A connection caches at most
20,000 entries in all: a listing that would go past that is not cached, even a
folder smaller than 20,000 entries when the connection already holds many, and
then each file costs a check again.

## Remote clusters

Each cluster has its own SFTP endpoint. A remote cluster shows only its own
servers, so two clusters mean two addresses and two host keys. The same
credentials work on each endpoint, as long as the user can read the servers
there.

An admin sets up a remote endpoint under **Clusters**, in the cluster's SFTP
drawer:

1. Click **Create token**. The token is shown once. Gameplane keeps
   two active tokens per cluster at most, so revoke an old one before making a
   third.
2. Install the chart on the remote cluster with SFTP on and the central panel
   as its API:

   ```sh
   helm upgrade gameplane charts/gameplane --reuse-values \
     --set sftp.enabled=true \
     --set sftp.apiURL=https://panel.example.com \
     --set sftp.serviceTokenSecret=gameplane-sftp-remote-token
   ```

   The Secret `gameplane-sftp-remote-token` must hold the token in its `token`
   key. Add `sftp.apiCASecret` if the panel uses a private CA.
3. Set the endpoint address and host key fingerprint in the drawer, so the
   users of that cluster see the right address.

The remote endpoint sends each login and file operation to the central API, and
the API reaches the files through the remote gateway. The remote cluster must
be able to reach the central API over HTTPS. `sftp.apiURL` must start with
`https://`; the chart refuses an `http://` address, and the SFTP pod does not
follow redirects. If the API cannot be reached, logins fail, and the SFTP pod
logs a clear message about the API. Open sessions are closed after about 2
minutes without a successful check with the API.

## Stopped and sleeping servers

You can edit the files of a stopped server over SFTP, and the Files tab shows
them too. Gameplane starts a small file-only pod that mounts the server's
storage. The game does not start, and no player port opens. A sleeping server
is not woken up by browsing its files.

- The first `ls` may take up to a minute while the pod starts. If the pod does
  not come up in time, the request fails and you can retry.
- If you start the server while files are open, file operations fail with
  "server not available, try again" until the game is up. The game starts after the file-only pod is removed.
- The file-only pod is removed after `operator.filesIdleTimeout` (default
  `10m`) without file access.

## Revoking access

Revoking a key, revoking or regenerating the password, disabling a user, or
deleting a user closes their open SFTP sessions. This happens within about 60
seconds. New logins with the revoked credential fail straight away.

Admins do this from the user's row in **Users**, with `users:manage`.

Resetting a user's dashboard password, there or with `bootstrap-admin --force`,
also removes all of their SFTP keys and their SFTP password. The user adds their
keys again on their profile.

## Troubleshooting

**The connection is refused or times out.** Check that the Service has an
address (`kubectl -n gameplane get svc gameplane-sftp`), that the port is open
on your firewall or load balancer, and that `sftp.enabled` is true.

**Login fails with the right password.** A password is replaced when
you regenerate it, so make sure you copied the newest one. Check that you can
read the server in the username. For `alice+survival`, `survival` must be in
the default games namespace. For `alice+events/lobby`, the namespace must be
spelled right. Check that the key is still on your profile.

**Too many attempts.** The API limits logins per user and per source address.
Wait a minute and try again.

**The host key changed warning.** Compare the fingerprint with your profile
page. If it differs, the endpoint's key changed, for example after the
`gameplane-sftp-host-key` Secret was deleted. Do not accept the new key until
an admin confirms it.

**"Permission denied" on upload or rename.** You can read the server but do not
have `servers:write` on it, or the path is a server folder itself. Server
folders are read-only over SFTP.

**The game cannot write a world or config I uploaded.** Files uploaded before
this version belong to the agent without group write. Uploading over an
existing file keeps its old group and mode, so delete the file first
(`rm <path>`) and then upload it again, or use `chown <game uid> <path>` on
each entry where `chown` is available (see [Owners and chown](#owners-and-chown)).

**An upload stops with "file too large".** The file is bigger than
`files.maxUploadSize`. Raise the value with `helm upgrade --reuse-values`.

**Files of a stopped server do not appear.** Wait a minute and retry. If it keeps failing,
check that the server's file-only pod (`<server>-files`, label
`app.kubernetes.io/name=gameplane-files`) in the games namespace is running.

**The session closes on its own.** It was idle for longer than
`sftp.idleTimeout`, the key or password was revoked, the SFTP pod could not
confirm the session with the API for 2 minutes, or the server pod could not be
reached. The SFTP pod's logs show which.

Logs: `kubectl -n gameplane-system logs deploy/gameplane-sftp`. Audit entries for SFTP
file changes show `source: sftp` in the audit log.

## Related

- [Security notes](security.md) for the threat model of optional components.
- [Install](install.md) for the full list of Helm values.
- The Files tab in the dashboard uses the same permissions and limits.
