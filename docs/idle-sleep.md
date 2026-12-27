# Idle sleep and wake

A server with no players still uses CPU and memory. With idle auto-sleep,
Gameplane stops an empty server after a while and starts it again when it is
needed. The world and settings stay on disk. Idle sleep is off by default and
is set per server.

How it works inside is described in
[Sleep an idle server](architecture.md#sleep-an-idle-server).

## Turn it on

1. Open the server and go to **Settings → Lifecycle**.
2. Turn on **Idle auto-sleep**.
3. Under **Sleep after**, enter the minutes with zero players, from 5 to 1440.
   The default is 30.
4. Choose how the server wakes (see below), then save.

To save these settings, you need `server.view` and both
`settings.lifecycle.view` and `settings.lifecycle.edit` for each field you
change. Check `idle.enabled`, `idle.afterMinutes`, `idle.wakeWindows` and
`idle.wakeOnConnect` in the access preview. Ownership alone cannot save them.

The same in YAML:

```yaml
spec:
  idle:
    enabled: true
    afterMinutes: 30
    wakeOnConnect: true
    wakeWindows:
      - "0 17 * * 1-5"
```

The server is stopped the same way as with **Stop**, so the game can save first.
See [server shutdown time](server-shutdown.md).

## Wake a sleeping server

| Way | How |
| --- | --- |
| By hand | Select **Wake** at the top of the server's page. You need `server.view` and `power.wake`. |
| On a schedule | Add up to 8 **Wake windows**. Each is a five-field cron expression. The times are in UTC. |
| When a player joins | Turn on **Wake on connect**. |
| With a link | The owner can allow a visitor to wake an idle server. The owner must still have `server.view`, `power.wake` and access to read `suspend`. A manual stop prevents this wake. See [share links](server-tasks.md#share-a-status-link). |

A Block on a required permission prevents that action, including a wake
through the owner's share link. Waking takes as long as a normal start.

A wake window only marks when to wake. It does not keep the server awake: if
nobody joins, the server sleeps again after the **Sleep after** time.

### Wake on connect

While the server sleeps, a small pod holds its ports and wakes it when a player
tries to join. This costs one small pod per sleeping server. In games that only
use UDP, the first attempt wakes the server and the player joins on a retry.

Some game templates mark all their ports as unable to wake a server. The option
is then not available. For servers behind a relay, see
[tunnels](tunnels.md#interaction-with-idle-auto-sleep-and-wake-on-connect).

## When a server does not sleep

The **Sleep** card on the Overview tab shows the state and the reason.

| What you see | Why |
| --- | --- |
| **Will never sleep** | The game does not report how many players are online. Gameplane never treats "unknown" as "empty". |
| "Empty, sleeping in …" | The server is empty and waits for the **Sleep after** time. A player who joins resets it. |
| "Stopped by user" | Someone stopped it by hand. No wake window or player can start it. Use **Start**. |
| Condition `IdleScheduleInvalid` | A wake window is not a valid cron expression. Correct it in **Settings → Lifecycle**. |

The countdown also starts over when the server's agent stops reporting.
