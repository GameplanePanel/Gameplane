# gameplane-telemetry-receiver

Collects the usage reports of your own panels and shows them on a private dashboard.

```sh
helm install gameplane-telemetry-receiver oci://ghcr.io/gameplanepanel/charts/gameplane-telemetry-receiver \
  --version <Gameplane version> --namespace gameplane-system
```

Install it in the namespace of the `gameplane` release, with this release name. It needs the panel's API there. While it is installed and `api.telemetry.endpoint` of the main chart is empty, the panel sends its reports to it. Settings: [`values.yaml`](values.yaml). The volume with the collected reports is kept on uninstall. Guides: [`docs/install.md`](../../docs/install.md#telemetry), and [`docs/telemetry-provider.md`](../../docs/telemetry-provider.md) to receive reports from other installs.
