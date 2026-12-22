# Monitoring for production: platform alerts and four new Grafana dashboards

With `grafanaDashboards.enabled` and `prometheusRules.enabled` the chart now
ships Overview, API, Game Servers and Backups dashboards, and 19 more alerts,
such as API down, stale backup schedules, failed restores and full disks. The
API and operator export the metrics behind them. If you already have both
settings on, new alerts can start firing after the upgrade; each one is
explained in [monitoring.md](https://github.com/GameplanePanel/Gameplane/blob/master/docs/monitoring.md#alerts).
Also fixed: `GameplaneMemoryPressure` had no data with kube-prometheus-stack,
and disk usage was missing for volumes with a root-only `lost+found`.
[PR #1362](https://github.com/GameplanePanel/Gameplane/pull/1362)
