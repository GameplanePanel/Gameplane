# Contract: install step

## Pod `<server>-install`

| Part | Value |
|---|---|
| Labels | `app.kubernetes.io/name: gameplane-install`, server name. None of the game's labels, so no Service, game policy or agent rule selects it |
| Init container `runner` | Agent image; copies the static runner into a shared folder |
| Container `install` | The template's install image; command: the runner; script mounted read-only from `<server>-launch` |
| Storage | Only this server's volume at `install.mountPath` (default `/mnt/server`), and an `emptyDir` with a size limit for `/tmp` and the home folder |
| Environment | The game's, computed the same way, without RCON values |
| User | Restricted panel: the server's user and group, no root, no capabilities, no privilege escalation, default seccomp. Restricted setting off: root with the container runtime's default capabilities; the runner then gives the files to the server's user |
| Service account token, agent certificate, host access | None |
| Node choice | As the game pod: selector, tolerations, volume location |
| Restart | Never; `activeDeadlineSeconds` = time limit + 5 minutes as a backstop |
| Network | Existing default deny, DNS, and the public egress rule of games (TCP 443 and 80, private ranges excluded). No incoming traffic, no API server |

A server can never choose the user, image or script; only the template can.

## Runner (`agent install-run`)

1. Marker present and no request newer than it: end with "already installed".
2. Print a header, start the script with the shell, in its own process group.
3. Every 5 seconds compare used space with the server's storage size; every second check the time limit. Over a limit: `SIGTERM`, 10 seconds, `SIGKILL` to the group.
4. On exit code 0 look at the volume. No regular file: `NothingInstalled`. Less than 1 MiB: installed, with a warning.
5. As root: give all files to the server's user.
6. Write the marker to a temporary file, sync, rename. Write the result as the container's termination message (JSON, at most 4 KiB).

Output is passed on unchanged. Values of secret settings are replaced by `***` in it, when they are at least 6 characters long.

## Reasons

| Reason | Repeats by itself |
|---|---|
| `ScriptFailed` (exit code) | no |
| `NothingInstalled` | no |
| `TimeLimit` | no |
| `StorageFull` | no |
| `ImageUnavailable` (after 10 minutes), `ImageNotAllowed` | no |
| `NeedsRoot`: failed, and a package manager or `chown` was refused | no |
| `Cancelled` | no |
| `PodLost`: node failure, eviction | up to 3 times, then a person |

## Order with other work

Start: hold the game at zero, wait for the file-only pod to go, run the install, wait for its pod to end, start the game. A suspended new server does not install until it is started. Reinstall: optional backup must succeed first, then stop, then install, then start if it was running. The files stay; the script may overwrite them.

Restore and clone set `Installed` when the files have no marker. Wipe removes the marker with the files.
