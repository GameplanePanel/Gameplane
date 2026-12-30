# gameplane-audit-syslog-bridge

Forwards every audit event of the panel to your syslog or SIEM collector. The API delivers events in order and retries until the bridge accepts them.

```sh
helm install gameplane-audit-syslog-bridge oci://ghcr.io/gameplanepanel/charts/gameplane-audit-syslog-bridge \
  --version <Gameplane version> --namespace gameplane-system \
  --set syslog.addr=syslog.example:514
```

Install it in the namespace of the `gameplane` release, with this release name. Settings: [`values.yaml`](values.yaml). The generated token Secret is kept on uninstall. Guide: [`docs/install.md`](../../docs/install.md).
