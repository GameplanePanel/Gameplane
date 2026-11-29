# Contract: alert relay (`push-relay`)

The relay has no database and no Kubernetes access. It knows device ids and transports, never users, servers or alert text.

## API → relay (inside the cluster)

Authenticated with the shared key from the chart-made Secret (`Authorization: Bearer <key>`), over the cluster network; the Service is ClusterIP and a NetworkPolicy admits only the API.

- `POST /internal/v1/wake` — `{wakes: [{deviceId, alertId, transport, endpoint?}]}`. `endpoint` is the UnifiedPush URL or the Apple device token, sent only for those transports. Answer `{results: [{deviceId, delivered: bool, reason?}]}`; `reason` is one of `no_stream`, `endpoint_gone`, `apns_rejected`, `apns_unavailable`. `endpoint_gone` makes the API clear that device's endpoint.
- `POST /internal/v1/drop` — `{deviceIds: []}`: close those streams now (revoke, sign-out, alerts off). Must take effect within seconds (SC-006).
- `GET /internal/v1/status` — `{streams: <count>, apns: {configured: bool, lastError?}}`, used for `/mobile/v1/meta` and the settings page.

## Device → relay (public, through the panel's ingress at `/push/`)

- `GET /push/v1/stream` (WebSocket) with `Authorization: Bearer <ticket>`. The relay verifies the ticket's signature and expiry offline. One stream per device; a second stream for the same device closes the first.
  - relay → device: `{"type":"wake","alertId":"…"}`, `{"type":"ping"}` every 30 s.
  - device → relay: `{"type":"renew","ticket":"…"}` before the ticket expires; `{"type":"pong"}`.
  - an expired ticket that was not renewed closes the stream with code 4401.
- Per-IP connection and message rate limits; messages over 1 KiB are refused.

## Relay → outside

- **UnifiedPush**: `POST <endpoint>` with body `{"alertId":"…"}`; `https` only, dialled through `netguard.IsPublic`; `404` or `410` reports `endpoint_gone`.
- **Apple (only with the admin's key, FR-037)**: one request to Apple's push service per wake, signed with the admin's key (ES256 provider token, key id and team id from the Secret), topic = the configured bundle identifier, payload: a generic title ("Gameplane"), `mutable-content`, and `alertId`. No panel address, server name or event text is sent. The app's notification extension fetches the alert from its panel and fills in the text; when that fetch fails the generic title stays.
- No other outbound connection exists. With the relay disabled nothing is deployed and the API sends nothing (FR-020).

## Failure rules

- Relay down: the API keeps writing `mobile_alerts`; devices fetch them at their next connect or app open. Nothing is retried through the relay later than 2 minutes after the event.
- Relay restart: streams reconnect with backoff (1 s to 60 s, jittered); the device then calls `GET /mobile/v1/alerts?after=` to catch up.
