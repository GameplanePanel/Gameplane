# Notifications

Gameplane can push cluster events — a server going unhealthy, a backup or
restore finishing — to external sinks: **Discord**, **Slack**, **ntfy**,
**SMTP** (email), or a **generic webhook**. Configure sinks under
**Admin Settings → Notifications** or with `PUT /admin/config/notifications`.
The settings row holds references. Credential values live in Kubernetes
Secrets or the standalone installation's encrypted credential store.

Like the [audit sinks](install.md#audit-log), notifications **mirror, they
never gate**: delivery is best-effort from a bounded in-memory queue, and a
slow or down sink never blocks reconciliation or an API request.

## Events

| Event | Fires when | On by default |
|---|---|---|
| `server.unhealthy` | a GameServer's phase escalates to `Failed` (bad image, persistent crash-loop, non-zero exit), or a previously-healthy server loses its agent heartbeat | yes |
| `server.recovered` | a server with an outstanding `server.unhealthy` alert becomes healthy again — ordinary starts never fire it | yes |
| `backup.failed` | a Backup enters phase `Failed` | yes |
| `backup.succeeded` | a Backup enters phase `Succeeded` | no |
| `restore.failed` | a Restore enters phase `Failed` | yes |
| `restore.succeeded` | a Restore enters phase `Succeeded` | no |

A sink with no explicit event filter receives the defaults above (failures
plus the paired recovery). User-intended transitions — stopping, suspending —
never notify.

**Restart semantics:** only transitions observed while the API pod is running
are notified. A backup that starts *and* fails entirely while the API is down
is missed by the sinks (it is still visible in the dashboard, `kubectl`, and
the `GameplaneBackupFailed` Prometheus alert). There is deliberately no
cross-restart watermark.

An observed transition reaches each matching sink along this path:

```mermaid
flowchart TD
    A["Watchers on GameServer, Backup and Restore status"] --> B{"Transition maps to an event type?"}
    B -->|No| Z["Ignored"]
    B -->|Yes| C["Enqueue without blocking (queue of 256)"]
    C -->|Queue full| D["Dropped, counted in metrics"]
    C --> E["Worker matches each sink's event filter"]
    E --> F{"Sink has a configRef?"}
    F -->|No| G["Counted as skipped_no_secret"]
    F -->|Yes| H["Read the sink Secret"]
    H --> I{"PostgreSQL: dispatch claim won?"}
    I -->|No| Z2["Skipped, another replica owns it"]
    I -->|Yes| J["Deliver with retries at 0, 2 s and 8 s"]
    J --> K["sent"]
    J --> L["failed, 4xx responses not retried"]
```

## Sink credentials (Secrets)

**Add sink** stores the credential as `gameplane-notify-<sink>` in the
**API credentials namespace** and sets the sink's `configRef`. The form uses
`PUT /admin/notifications/sinks/{name}/secret` and then saves the settings.
You need `config:notifications:read`, `config:notifications:manage` and
`config:notifications:replaceCredential` to do both. The panel-wide
`config:read` and `config:manage` permissions also cover these operations.

- Give each sink a dedicated Secret labelled
  `gameplane.local/notification-sink=true`. The notifier rejects reserved
  infrastructure names, conflicting service labels, GameServer owners and
  console credentials. Reads require a live Secret with a UID and revision.
- The panel can rotate or delete only its own Secrets with
  `gameplane.local/managed-by=gameplane-api`, no owner references and no
  other sink using that name. Rotation and removal need read access and
  `config:notifications:replaceCredential` or
  `config:notifications:removeCredential`, respectively. A credential
  operator can rotate an existing sink without editing the settings.
- When a sink is removed, the dashboard requests cleanup only for the
  reviewed revision. A changed or newly referenced Secret stays in place.
  Review remaining credentials before removing them at their source.
- An empty SMTP password keeps the hidden value when the host, port,
  transport, username, sender and recipients stay the same. Enter a new
  password to change those settings on a password-protected sink.

Expected keys per kind. Every `url` must be `https://`: plain `http://` is
refused when the sink is saved and again at each delivery, so a sink saved
before this rule fails its deliveries (and its test send answers 502) until
its URL is changed. For a receiver with a private CA, set
`api.trustedCA.configMapName` (see
[URLs that carry credentials](security.md#urls-that-carry-credentials)).

| Kind | Keys |
|---|---|
| `discord` | `url` — the Discord webhook URL |
| `slack` | `url` — the Slack incoming-webhook URL |
| `ntfy` | `url` — the topic URL, e.g. `https://ntfy.sh/my-topic` (self-hosted servers work the same); optional `authorization` (the form's *access token* is stored as `Bearer <token>`) |
| `webhook` | `url`; optional `authorization` (sent verbatim as the `Authorization` header) |
| `smtp` | `host`; `from`; `to` (comma-separated); optional `port` (default `587`), `username` + `password` (AUTH PLAIN), `tls` = `starttls` (default) \| `implicit` \| `none` |

To manage credentials with `kubectl` or GitOps, provision a dedicated
Secret and set the sink's `configRef` to its name via
`PUT /admin/config/notifications`. Rotate or remove the Secret at its source.

```sh
# A Discord sink Secret named "team-alerts", managed outside the dashboard:
kubectl -n gameplane-system-credentials create secret generic team-alerts \
  --from-literal=url='https://discord.com/api/webhooks/…'
kubectl -n gameplane-system-credentials label secret team-alerts \
  gameplane.local/notification-sink=true
```

Note: `net/smtp` refuses to send AUTH PLAIN credentials over an unencrypted
connection, so `tls: none` only works for unauthenticated relays.

## Payloads

- **discord** — one embed, red for failures / green for recoveries and
  successes, timestamped.
- **slack** — a plain `{"text": …}` message (works with every
  incoming-webhook variant and most compatibles, e.g. Mattermost).
- **ntfy** — a plain-text POST to the topic URL with the metadata in ntfy
  headers: `Title` is the event headline, `Priority` is `high` for
  failures and `default` otherwise, `Tags` picks the emoji.
- **webhook** — the full structured event:

  ```json
  {
    "type": "backup.failed",
    "ts": "2026-07-04T10:12:00Z",
    "kind": "Backup",
    "name": "nightly",
    "namespace": "gameplane-games",
    "message": "restic exited with code 1",
    "instance": "prod",
    "language": "en",
    "title": "[prod] backup failed: gameplane-games/nightly",
    "text": "[prod] backup failed: gameplane-games/nightly — restic exited with code 1"
  }
  ```

- **smtp** — a plain-text mail with the same fields.

`instance` is **Admin Settings → General → Instance name**, so alerts from
different Gameplane installs are tellable apart.

## Language

Each destination can have its own language. Set `"language": "<tag>"` on the
sink in `PUT /admin/config/notifications`, or pick it in the destination form
when that is available. Leave it out to use the instance default language
(**Admin Settings → Language**, the `i18n` config section), which falls back to
English. A tag that this release does not offer is rejected with `400` and the
message id `server.i18n.unknown_language`. The headline (`title`) and the fixed
sentences (for example the test-send body) are translated; the Kubernetes
`reason` and `message` of an event are quoted verbatim in English. The test
send (`POST /admin/notifications/sinks/{name}/test`) uses the destination's
language.

`language`, `title` and `text` are additive: every other field keeps its name
and value. `language` is the language the text was rendered in.

## Testing a sink

`POST /admin/notifications/sinks/{name}/test` requires read access and
`config:notifications:test`. It sends a synthetic event to the saved sink.
A successful delivery returns `200 {"delivered":true}`. An unknown sink
returns `404` and a missing `configRef` returns `422`. Lookup and delivery
errors return a generic `502` to protect the recipient and credentials.
The endpoint limits each IP to about 12 requests per minute.

## Delivery semantics and observability

Failed deliveries are retried twice (2 s, then 8 s backoff) on network
errors and 5xx; a 4xx response (revoked webhook, bad token) is not retried.
Outcomes are counted at `/metrics`:

```
gameplane_notify_deliveries_total{kind="discord|slack|smtp|webhook|ntfy|queue",
                                  result="sent|failed|dropped|skipped_no_secret"}
```

Watch `failed`/`dropped`/`skipped_no_secret` — a growing delta means alerts
admins are counting on aren't arriving. Sink dials are guarded by the same
SSRF dial-guard the operator uses for module sources; see
[security](security.md#notifications).
