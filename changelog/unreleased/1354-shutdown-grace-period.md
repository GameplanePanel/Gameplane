# Give a game more time to save when its pod is shut down

A game module can now set how long its game gets to save and exit after
Kubernetes asks it to stop (`terminationGracePeriodSeconds` in the template,
1 to 600 seconds), and each server can override it under Settings → Lifecycle →
**Shutdown grace period**. Unlike the stop command, it also covers node drains
and evictions. The default stays at 30 seconds, and a change applies at the
server's next start, so upgrading restarts no game. The old "Termination grace
period" setting is now called **Stop command timeout**, which is what it always
controlled; its value and field (`stopGracePeriodSeconds`) are unchanged. See
[Shutdown time](../../docs/module-authoring.md#shutdown-time). [PR #1354](https://github.com/GameplanePanel/Gameplane/pull/1354)
