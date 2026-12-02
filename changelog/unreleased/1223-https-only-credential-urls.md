# Breaking: OIDC issuers, notification sinks, remote kubeconfig servers and the S3 audit endpoint must use https

OIDC issuers, notification sink URLs (Discord, Slack, webhook, ntfy), remote
cluster kubeconfig servers and the S3 audit endpoint must now be `https://`;
plain `http://` is refused with no opt-in, and so are the authorization and
token endpoints an issuer's discovery document names. The
`api.audit.s3.insecure` chart value is removed; a leftover
`--audit-s3-insecure` keeps the S3 audit sink off with an error. Before
upgrading, move these endpoints to https: `helm upgrade` fails while
`api.oidc.issuer` is `http://` or `api.audit.s3.insecure` is `true`, and
saved values are refused when used, never rewritten (an `http://` dashboard
provider cannot sign in and the authentication settings cannot be saved until
it is fixed, an `http://` sink fails every delivery, a cluster with an
`http://` server turns Unhealthy with `BadKubeconfig`). For a receiver with a
private CA, set the new `api.trustedCA.configMapName`. See
[URLs that carry credentials](../../docs/security.md#urls-that-carry-credentials).
[PR #1223](https://github.com/GameplanePanel/Gameplane/pull/1223)
