# Breaking: a custom audit webhook and a custom telemetry endpoint must use https

`api.audit.webhook.url` and `api.telemetry.endpoint` must now be `https://`;
plain `http://` is refused with no opt-in, and so is a redirect to http.
Before upgrading, move these receivers to https: `helm upgrade` fails while
either value is `http://`. Outside Helm, a `--audit-webhook-url=http://…`
keeps the audit webhook off with an error (events still go to the database),
and a `--telemetry-endpoint=http://…` stops the API at startup. The bundled
audit syslog bridge and bundled telemetry receiver are unaffected. For a
receiver with a private CA, set `api.trustedCA.configMapName`. See
[URLs that carry credentials](../../docs/security.md#urls-that-carry-credentials).
[PR #1229](https://github.com/GameplanePanel/Gameplane/pull/1229)
