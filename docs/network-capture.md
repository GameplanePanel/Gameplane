# Network capture

Network capture records the raw traffic of a game server to a file that you can
open in Wireshark. Use it to find out why players cannot connect or why a
protocol misbehaves. It is off by default.

> [!CAUTION]
> A capture contains real player data: IP addresses, game messages and, for some
> games, chat or passwords. Nothing is removed from the file. Record as little
> as you need, and delete it when you are done.

## Turn it on

Capture is turned on twice, for the installation and for each server, so that no
server is recorded by accident. How the installation part works depends on
`podSecurity.enforceRestricted`. Read
[Network Capture Security Exception](security.md#network-capture-security-exception)
first: both ways need extra rights in the cluster.

### With Restricted game pods (the default)

`podSecurity.enforceRestricted` is `auto` by default. With `auto` or `true`,
game pods never get a recorder. A separate worker with host-level rights records
instead. The security section above explains the risks and which clusters are
supported.

1. Set the Helm value `capture.enabled: true` in the main chart.
2. Install the [add-on](addons.md) for the separate worker:

   ```sh
   helm install gameplane-node-diagnostics \
     oci://ghcr.io/gameplanepanel/charts/gameplane-node-diagnostics \
     --version <Gameplane version> --namespace gameplane-system
   ```

3. An administrator allows each server through the API with
   `POST /servers/{name}:capture-node-enable`. The dashboard has no switch for
   this.
4. On the server, open the **Capture** tab and select **Enable Capture**.

### Without Restricted game pods

With `podSecurity.enforceRestricted: false`, the recorder runs in the game's own
pod.

1. Set the Helm value `capture.enabled: true`.
2. On the server, open the **Capture** tab and select **Enable Capture**. The
   game is not restarted.

The switch in **Settings → Network capture** uses the same enable and
disable operations on save. New servers start with capture and node
diagnostics off, including clones and servers created from CSI snapshots.
Enable them explicitly on the new server.

## Record traffic

1. Open the **Capture** tab and select **Start Capture**.
2. Leave **Packet Filter** empty to record only the server's own ports, or enter
   a filter in pcap syntax, for example `tcp port 25565`. Use IP addresses and
   port numbers, not names.
3. Set **Max Duration** and **Max Size**. The recording stops at whichever comes
   first.
4. Set how long to keep the file under **Retention**.
5. Select **Start Capture**, then reproduce the problem.
6. Select **Stop Capture**, or wait for a limit.
7. Download the file from the **Captures** list. It is a PCAPNG file.

> [!WARNING]
> In v0.6.4 and earlier, a filter with `not`, `!`, `&&`, `||` or a mix of `and`
> and `or` can record the wrong traffic without an error. Use a simple filter
> there. v0.6.5 fixes this.

## Limits

| Limit | Value |
| --- | --- |
| Duration | 1 to 3600 seconds |
| Size | Up to `capture.defaultMaxSizeBytes` (900 MiB by default) |
| Filter | 1024 characters |
| At the same time | One capture per server |
| Kept for | 24 hours by default, at least 60 seconds, at most 7 days |

When the recorder runs in the game's pod, finished files stay on a 1 GiB volume
there until they expire, and are lost when the pod is replaced. After one very
large capture, delete it or make the next one smaller. Otherwise the next one is
refused. Captures by the separate worker each have a 1 GiB volume of their own,
and by default at most 10 can exist at a time
(`maxCaptures` of the add-on).

The Helm values are listed in the
[installation guide](install.md#values-reference).

## Permissions

Check where the recorder runs. For a server pod, grant `captures:server:read`
at the server's placement. For the separate node worker, grant
`captures:node:read` across that cluster. A read grant shows metadata.
It cannot download packet contents.

| Task | Additional permission for that recorder |
| --- | --- |
| Enable or disable | `captures:server:enable` or `captures:server:disable`, or the corresponding `captures:node:` key |
| Start or stop | `captures:server:start` or `captures:server:stop`, or the corresponding `captures:node:` key |
| Download or delete a recording | `captures:server:download` or `captures:server:delete`, or the corresponding `captures:node:` key |

The node diagnostic opt-in and opt-out also require cluster-wide
administrative authority. The broad `captures:manage` grant keeps its
original scope. To change default retention in Settings you need full
server settings read and write access, capture visibility and
`captures:manage` for the active backend. Ownership alone grants no
capture duties.

For local downloads and deletions, upgrade to a sidecar that checks the
capture UID. The panel refuses a filename alone. See the
[upgrade procedure](upgrades/per-server-access.md#before-the-window).

## Turn it off

Select **Disable Capture** on the **Capture** tab. This stops a running capture
and blocks new ones. A recorder in the game's pod stays there, idle, until the
pod is next recreated, because Kubernetes cannot remove it from a running pod.

## Troubleshooting

| What you see | What to do |
| --- | --- |
| No **Capture** tab | Check the cluster feature gate and the read permission for the active recorder. |
| "New captures are disabled at this cluster…" | `capture.enabled` is off on that cluster. |
| "capture already in progress on this server" | Stop the running capture first. |
| "cannot delete a running capture; stop it first" | Stop it, then delete it. |
| "invalid filter: unexpected character…" | Remove the character. Quotes, commas and semicolons are not allowed, for example. |
| "maxSizeBytes must be 1..…" | Choose a smaller size. |
