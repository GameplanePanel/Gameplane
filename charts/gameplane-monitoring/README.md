# gameplane-monitoring

Gameplane add-on chart: Prometheus Operator monitors, alert rules and Grafana
dashboards for the panel, the operator, the game servers, the tunnel relays and
the bundled database. It runs no Pod.

It needs the Prometheus Operator CRDs and a Gameplane install of the same version
in the same namespace, and must be installed under its own name:

```sh
helm install gameplane-monitoring \
  oci://ghcr.io/gameplanepanel/charts/gameplane-monitoring \
  --version <Gameplane version> -n gameplane-system \
  --set-json 'serviceMonitors.scrapeNamespaceSelector={"matchLabels":{"kubernetes.io/metadata.name":"monitoring"}}'
```

| Setting | Default | What it does |
|---|---|---|
| `serviceMonitors.enabled` | `true` | Monitors for the operator, API, agents, relays and bundled database |
| `serviceMonitors.scrapeNamespaceSelector` | `{}` | Namespace of your Prometheus; opens the metrics ports to it. Required while the main install has its network policies on |
| `serviceMonitors.externallyManagedPolicy` | `false` | You bring the scrape policies yourself |
| `rules.enabled` | `true` | Alert rules |
| `dashboards.enabled` | `true` | Grafana dashboards, as ConfigMaps for the Grafana sidecar |
| `serviceMonitors.labels`, `rules.labels`, `dashboards.labels` | | Labels your Prometheus or Grafana selects on |

Setup and the runbook of every alert: [docs/monitoring.md](../../docs/monitoring.md).
