# SFTP access to game server files

Gameplane can serve the files of your game servers over SFTP, so you can use
FileZilla, WinSCP or the `sftp` command to upload worlds and mods, and download
backups. SFTP is an add-on: a chart of its own, `gameplane-sftp`, that you
install beside the `gameplane` release.

Every login and every file operation goes through the Gameplane API as the
signed-in user. The SFTP pod keeps no game data. Permissions, ownership and
the audit log work the same as in the Files tab, so a user can only reach
what they could already reach in the dashboard.

## Turn it on

Install the add-on in the namespace of the `gameplane` release, with the same
version as Gameplane:

```sh
helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp \
  --version <Gameplane version> --namespace gameplane-system
```

From a checkout, run `helm dependency build charts/gameplane-sftp` once and use
`charts/gameplane-sftp` instead of the `oci://` address, without `--version`.
The add-on uses the image registry and tag of the main install. The panel
notices it within two minutes, without a restart; until then logins fail.

Coming from a release where SFTP was a setting of the main chart? Follow the
[upgrade guide](upgrades/split-charts.md#sftp). The host key, the service token
and the address stay the same.

By default the endpoint is a `ClusterIP` Service on port `2222`, which only
reaches the cluster from inside. To accept connections from your network, pick
an exposure:

| Value | Use it when |
| --- | --- |
| `serviceType: LoadBalancer` | Your cloud or load balancer gives the Service an address. Set `loadBalancerIP` to request one. |
| `serviceType: NodePort` | Clients can reach a node address. Set `nodePort` (30000-32767) to fix the port. |
| `publicAddress` | Set this to the address users should type, for example `files.example.com:2222`. The profile page shows it. Without a port, it shows the port of the Service, or its node port with `NodePort`. |

Other values:

- `port` (default `2222`): the port the SFTP server listens on.
- `idleTimeout` (default `15m`): an idle SFTP session is closed after this.
- `maxSessionsPerUser` (default `4`) and `maxTransfersPerUser` (default `8`).
- `maxPreAuthPerIP` (default `8`): connections one address may have open
  while logging in; more are closed at once. Raise it if many users reach the
  pod from one address, for example behind a load balancer that hides client
  addresses.
- Metrics: with `serviceMonitor.enabled=true` the chart adds a
  `gameplane-sftp-metrics` Service (port 9102, in-cluster only, for the
  [monitoring certificate](monitoring.md#encrypted-scrapes)) and a ServiceMonitor. Without it the SFTP pod serves no metrics outside the pod.
- `files.maxUploadSize` of the main chart (default `20Gi`): the largest single file one upload can
  send, through SFTP and the dashboard. It accepts Kubernetes quantities
  (`Ki`, `Mi`, `Gi`, `Ti`, `K`, `M`, `G`, `T`) or a plain byte count. Uploads
  stream to the game's storage, and the agent refuses a file that would not fit
  in the free space while leaving 64 MiB free (a best-effort safeguard; see
  [security](security.md)).

The chart also creates a Secret named `gameplane-sftp-host-key` with the SSH
host key. It is created once and kept when you uninstall, so clients do not
see a changed key after an upgrade. To bring your own key, set
`hostKeySecret` to a Secret with a `host_key` entry in PEM format.
The service token the SFTP pod uses to talk to the API works the same way: the
chart creates `gameplane-sftp-service-token` once, unless `serviceTokenSecret`
names a Secret of yours. With Argo CD or `helm template`, make both Secrets
yourself, as described in [Argo CD and offline renders](#argo-cd-and-offline-renders).
To replace the token later, see [Local service token](#local-service-token).

Check that the pod is running:

```sh
kubectl -n gameplane-system get deploy gameplane-sftp
```

To turn SFTP off, run `helm uninstall gameplane-sftp -n gameplane-system`. The
host key and the service token are kept for the next install. Without the
add-on, the profile page has no SFTP section.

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

Then name them in the values of the add-on:

```yaml
hostKeySecret: sftp-host-key-v1
serviceTokenSecret: sftp-service-token-v1
```

A render without a cluster cannot read the main install either, so the add-on's
`main.*` and `image.registry` values must describe it. They are the keys of the
ConfigMap `gameplane-install`.

The token must be `gpsftps_` followed by exactly 43 characters, with no newline
at the end; the API ignores any other value and logs
`seed sftp service token`. To move an existing install without changing its host
key, copy the `host_key` value of `gameplane-sftp-host-key` into your Secret
instead of making a new key.

If your secret manager should fill the default name instead, leave
`serviceTokenSecret` empty, set `useExistingLocalServiceToken=true`
and provide `gameplane-sftp-service-token` yourself, before either pod starts.

## Local service token

The API and the SFTP pod read the `token` key of the same Secret:
`serviceTokenSecret` when it is set, otherwise
`gameplane-sftp-service-token`. Keep `apiURL` empty on the panel's own
cluster; [remote clusters](#remote-clusters) use a token made in the central
panel instead. Never put a token in Git or Helm values.

To rotate, create a Secret with a new name and change
`serviceTokenSecret`, which restarts the SFTP pods. If you keep
the same Secret, update it, wait a minute for the API to read it, then restart
the SFTP pods. A new seed revokes the previous seed and ends its sessions. Verify a
login with a scoped account. If the registration already has two active
administrator-issued tokens, revoke an unused token before retrying the
rollout. Check the API log if the new credential cannot log in.

A revoked token stays revoked across restarts, including after it leaves
the 30-day history. For a rollback, retain the current Secret or generate
a fresh one. Keep the SSH host key unchanged.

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

The dashboard checks the length and creation time against your current
profile before showing a password. It closes the dialog if a refresh shows
that the password changed or was revoked. Copy also checks the current
browser session. If the dashboard cannot confirm a password, check that the
API is up to date, refresh the page and generate a new password. The first
request may already have replaced your old password.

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
Email tags work too. Use `alice+games@example.com` for the server tree or
`alice+games@example.com+survival` for direct access to `survival`.
The target separator follows the complete email address.

Your SFTP username, shown under **Settings, SFTP**, is your display name by
default, so SSO users do not have to type their email address: `alice` and
`alice+survival` work. If another account already has that name, or it has a
space, `/` or `+`, your SFTP username is your panel username instead. You can
choose another SFTP username on the same page, or reset it to the default. Your
panel username always keeps working too.

### Permissions

- A server appears in SFTP when your account can view that server, use
  `connect` and list at least one path. When you use a target login,
  the session stays bound to that server's UID.
- The Files tab and SFTP use the same path selectors and Blocks. Reading a file
  over SFTP needs both read and download access. An upload needs upload access
  plus create on a new file or write on an existing file. A rename checks both
  paths, including each moved file and any destination it replaces.
- On Linux, a scoped file rename needs `files.rename` on both paths,
  `files.delete` and `files.read` on the source, and `files.create` and
  `files.list` on the destination. An overwrite also needs `files.write`
  and `files.read` on the existing destination. The Files tab and SFTP
  both refuse an overwrite-only grant. Another process can remove the
  destination between the agent's inspection and the kernel's rename.
  For directories, the destination needs `files.mkdir` and `files.list`,
  plus `files.delete` to replace an existing empty directory. Moving a
  directory also requires coverage of its descendants at both paths.
  A path can contain up to 128 components below the server root. A move
  fails if any child would exceed that limit at its new location.
- Surviving panel grants and server ownership retain their documented file
  operations, subject to each operation's view requirements and Blocks.
- The root and the server folders are read-only over SFTP. You create, rename
  and delete files inside a server, not the server folder itself.
- Dotfiles such as `.env` are listed and can be read, written, renamed and
  deleted like any other file. Gameplane's own files are hidden and refused:
  names starting with `.gameplane` (for example `.gameplane-mods.json`) and the
  temporary names of writes in progress. The Files tab shows the same.
- An SFTP session has no shell, no commands and no port forwarding. It only
  moves files.

### Preview a move

From a signed-in panel session, send `POST /servers/{name}/access/preview`
with the server's cluster and namespace, the usual CSRF header and
`X-Gameplane-Server-UID`. Use the same UID in `expectedUid`. Both paths are
relative to the server's data root. For example, to check whether SFTP can
move a file to an unused name, send the following body.

```json
{
  "expectedUid": "replace-with-the-server-uid",
  "requests": [
    {
      "action": "files.rename",
      "selector": { "mode": "exact", "path": "incoming/map.zip" },
      "operation": { "transport": "SFTP", "name": "rename" },
      "value": { "kind": "file", "to": "maps/map.zip", "overwrite": false }
    }
  ]
}
```

Use `kind: "directory"` for a folder and `overwrite: true` to check
replacement of an existing entry. Supply all three fields in `value`.
To check the same move over HTTP, use `HTTP` and
`POST /servers/{name}/files/rename` for the operation. An SFTP Block can
deny the SSH move while the separate HTTP grant remains usable.

Read the returned decision's `status`. A `permitted` result covers the
proposed permissions only. The preview neither reads the files nor reserves
the name. The agent checks the actual entries again, including any overwrite
and each moved child. Both parent directories must already exist.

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
`runAsUser`. Both require `files.read` and `files.write` across the volume.
Changing an inode can affect hard links outside the selected folder. Use
`chown` per file or folder. OpenSSH has no recursive `chown`. The agent
accepts only the game's UID and GID, the `fsGroup` and the agent's own
IDs. Any other owner, including root, is refused with "Permission denied".
Under Restricted admission these commands fail with "Bad message".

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

An SFTP connection can cache up to 20,000 entries for five seconds from
the start of a listing. The cache key includes the server UID. Another
client's changes can take up to five seconds to appear. A write or delete
on this connection invalidates the affected entry, even if an earlier
listing finishes later. A listing that exceeds the limit stays uncached.

For a cached `stat` or `lstat`, the daemon still asks the API to check the
session, server UID and `files.stat` grant on that path. The API can confirm
permission without asking the agent to fetch the same metadata again.
When a client runs `rm *`, each file then needs one typed delete. The agent
checks the current grant and file type. If a folder replaced the file, the
delete fails. Likewise, `rmdir` only removes an empty folder.

An open directory handle refreshes the original path and UID before
returning more names after five seconds. The same rule covers virtual
server and namespace folders. If access changes, a name moves to a
different position or a server gets a new UID, reopen the directory.
A targeted session must reconnect to select a replacement server.

An active transfer stops within five seconds of access being withdrawn.
The daemon checks access again when at least two seconds have passed
since the previous read finished. A queued read can reuse the response.
Time spent waiting for a download or probe still counts toward the
five-second limit. The daemon rechecks slow packets before delivery.
Each new download or range request checks access itself.
If a file shrinks, a slow retry at the end of the file
requires a fresh check before the client receives a partial packet.
A denial discards that packet, the open response and all held bytes.
A reader keeps at most 128 skipped ranges and 4 MiB of data for
out-of-order requests.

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
2. Install the add-on on the remote cluster, beside its `gameplane` release,
   with the central panel as its API:

   ```sh
   helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp \
     --version <Gameplane version> --namespace gameplane-system \
     --set apiURL=https://panel.example.com \
     --set serviceTokenSecret=gameplane-sftp-remote-token
   ```

   The Secret `gameplane-sftp-remote-token` must hold the token in its `token`
   key. Add `apiCASecret` if the panel uses a private CA.
3. Enter the address and host-key fingerprint together. Use a DNS name,
   IPv4 address or bracketed IPv6 address with an optional port, for
   example `[2001:db8::1]:2222`. Use the full OpenSSH `SHA256:` fingerprint.
   If the endpoint changes while the drawer is open, copy any edits,
   reopen the drawer and verify both fields against the endpoint.

The drawer checks that the registration and token are still current before
showing a new service token. If the connection drops before you copy it,
check the active token list. Revoke the unusable token before issuing a
replacement. Removing someone's issuance permission does not revoke
tokens they already issued.

The remote endpoint sends each login and file operation to the central API, and
the API reaches the files through the remote gateway. The remote cluster must
be able to reach the central API over HTTPS. `apiURL` must start with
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

On the user's row in **Users**, `userSftp:read` shows key fingerprints
and password status. Revoking a key also needs `userSftp:revokeKey`.
Revoking the password instead needs `userSftp:revokePassword`. The broader
`users:manage` covers these operations. The panel checks whether you can
manage credentials for that account.

Resetting a user's dashboard password, there or with `bootstrap-admin --force`,
also removes all of their SFTP keys and their SFTP password. The user adds their
keys again on their profile.

## Troubleshooting

**The connection is refused or times out.** Check that the Service has an
address (`kubectl -n gameplane get svc gameplane-sftp`), that the port is open
on your firewall or load balancer, and that the `gameplane-sftp` add-on is installed.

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

**"Permission denied" on upload or rename.** Check the source and destination
path grants in **Server → Access**, including both destination rights for an
overwrite. Server folders themselves are read-only over SFTP.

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
Verify that the pod uses the upgraded agent image and that any [remote
gateway](multicluster-agent-gateway.md) is on the same release. The API waits
for the agent to confirm the current server UID on `/scoped/files/ready`.
An older image can pass its health check and still fail this probe. Granting
the user broader file access will not resolve a version mismatch.

**The session closes on its own.** It was idle for longer than
`idleTimeout`, the key or password was revoked, the SFTP pod could not
confirm the session with the API for 2 minutes, or the server pod could not be
reached. The SFTP pod's logs show which.

Logs: `kubectl -n gameplane-system logs deploy/gameplane-sftp`. Audit entries for SFTP
file changes show `source: sftp` in the audit log.

## Related

- [Security notes](security.md) for the threat model of optional components.
- [Install](install.md) for the full list of Helm values.
- The Files tab in the dashboard uses the same permissions and limits.
