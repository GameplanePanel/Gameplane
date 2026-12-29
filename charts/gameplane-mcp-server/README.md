# gameplane-mcp-server

A strictly read-only MCP server for cluster debugging. It has no network port: reach it with `kubectl exec -i -n gameplane-system deploy/gameplane-mcp-server -- /mcp-server serve`.

```sh
helm install gameplane-mcp-server oci://ghcr.io/gameplanepanel/charts/gameplane-mcp-server \
  --version <Gameplane version> --namespace gameplane-system
```

Install it in the namespace of the `gameplane` release, with this release name. Settings: [`values.yaml`](values.yaml). It cannot run beside a standalone panel. Security notes: [`docs/security.md`](../../docs/security.md#mcp-server-optional).
