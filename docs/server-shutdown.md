# Server shutdown time

When a server stops, the game needs time to save its world. If it takes too
long, Kubernetes kills it and the last changes can be lost. This page explains
how long a game gets and how to change it.

## What happens when a server stops

**Stop**, **Restart** and idle sleep follow the same order:

1. Gameplane sends the game's stop commands, if its template has any.
2. It waits until the game is no longer ready, or until the **Stop command
   timeout** ends.
3. Kubernetes asks the game to exit (`SIGTERM`).
4. The game has the **Shutdown grace period** to save and exit.
5. After that, Kubernetes kills it.

A game that exits sooner does not wait for the rest of the time.

When a node is drained, steps 1 and 2 do not happen. The game only gets the
shutdown grace period, so set it long enough for a full save.

## The two settings

Both are in **Settings → Lifecycle**.

| Setting | YAML field | Range | Default |
| --- | --- | --- | --- |
| **Stop command timeout** | `spec.stopGracePeriodSeconds` | 0 to 600 seconds | 30 |
| **Shutdown grace period** | `spec.terminationGracePeriodSeconds` | 1 to 600 seconds | The template's value, or 30 |

The stop command timeout has no effect when the template has no stop commands.

## Defaults per game

These official modules ask for more than 30 seconds:

| Module | Shutdown grace period |
| --- | --- |
| `conan-exiles` | 330 |
| `valheim` | 120 |
| `enshrouded` | 90 |
| `core-keeper`, `unturned`, `vintage-story` | 60 |

All others use 30 seconds. Conan Exiles, Core Keeper, Unturned and Vintage Story
are new modules that arrive with the release after v0.6.4. To see what a template
sets:

```sh
kubectl get gametemplate <template> \
  -o jsonpath='{.spec.terminationGracePeriodSeconds}'
```

Module authors: see [Shutdown time](module-authoring.md#shutdown-time).

## Change it for one server

1. Open **Settings → Lifecycle**.
2. Enter the seconds under **Shutdown grace period**. Leave it empty to use the
   template's value.
3. Save.

Or in YAML:

```yaml
spec:
  terminationGracePeriodSeconds: 180
```

In the panel, check `server.view`, `settings.lifecycle.view` and
`settings.lifecycle.edit` for `terminationGracePeriodSeconds`. This field
controls the pod's shutdown deadline. The game's stop command has a
separate `stopGracePeriodSeconds` setting. Ownership alone cannot save either.

## When a new value applies

Saving does not restart the game. A running game keeps the value it started
with.

| Event | Uses the new value |
| --- | --- |
| Stop, then Start | From that start on |
| Restart | From the new start on; the stop itself still uses the old value |
| Wake after idle sleep | Yes |
| Automatic template update | Yes, after the server has restarted on the new template |
| Upgrade of Gameplane, or another settings change that replaces the pod | The new pod can keep the old value until the next stop and start |

To see what the running game has:

```sh
kubectl -n gameplane-games get pod <server>-0 \
  -o jsonpath='{.spec.terminationGracePeriodSeconds}'
```

## Choose a value

Stop the server once and read the **Logs** tab: note how long the save takes,
then allow about twice that. A larger world needs more time. A high value has
one cost: a game that hangs keeps its stop or a node drain waiting that long.
