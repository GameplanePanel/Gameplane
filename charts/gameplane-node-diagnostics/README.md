# gameplane-node-diagnostics

Network captures taken by a separate privileged worker on the node, for servers whose game Pod must stay restricted. The chart creates the workers' namespace, its limits and the operator's rights there.

```sh
helm install gameplane-node-diagnostics oci://ghcr.io/gameplanepanel/charts/gameplane-node-diagnostics \
  --version <Gameplane version> --namespace gameplane-system
```

Install it in the namespace of the `gameplane` release, with this release name. Settings: [`values.yaml`](values.yaml). It needs `capture.enabled=true` in the main chart, and an administrator must allow each server.

Uninstalling it deletes the namespace and every capture file in it. Delete the finished node captures in the panel first: the operator loses its rights in the namespace with the chart.
