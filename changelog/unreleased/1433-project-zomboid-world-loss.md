# Breaking: copy your Project Zomboid world before updating its module to 2.0.0

The Project Zomboid module kept the world inside the container instead of on
the server's volume, so any restart lost it, and backups did not contain it.
Version 2.0.0 keeps it on the volume. The console, the actions and the save on
stop now work too, and the first start no longer runs out of memory.

**Updating the module replaces the pod, which holds the only copy of an existing
world.** A Module without `spec.version` updates by itself, so pin it to
`1.0.6` before you upgrade. While the server is still running, with no players online:

```sh
NS=gameplane-games
SERVER=my-server
kubectl exec -n "$NS" "$SERVER-0" -c game -- bash -c 'rcon --address "$(hostname -i):27015" --password "$RCON_PASSWORD" save'
kubectl exec -n "$NS" "$SERVER-0" -c game -- cp -a /home/steam/zomboid_data/. /home/steam/Zomboid/
kubectl exec -n "$NS" "$SERVER-0" -c game -- diff -rq /home/steam/zomboid_data /home/steam/Zomboid
```

The first command must answer `World saved`, and the last may only list
`server-console.txt` and files in `Logs/`. Then update the module, keep the same
server name, and make a new backup. Full steps: the module's
[README](https://github.com/GameplanePanel/module/blob/master/project-zomboid/README.md#upgrading-from-1x).
[PR #1433](https://github.com/GameplanePanel/Gameplane/pull/1433)
