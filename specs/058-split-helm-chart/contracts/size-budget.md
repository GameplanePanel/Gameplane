# Contract: the size budget (spec 058)

| Number | Bytes | Why |
|---|---|---|
| Kubernetes annotation limit | 262,144 | Where a k3s `HelmChart` with embedded content stores the chart |
| Embed limit for a packaged chart | 196,608 | The package is stored as base64, one third larger |
| Budget for the main chart | 166,608 | Embed limit minus the 30,000 bytes of SC-001 |
| Budget for each add-on chart | 196,608 | FR-022 |

`hack/check-chart-size.sh` packages each chart as the release does, prints one line per chart with its size, its budget and the room left, and exits non-zero when a chart is over its budget. It runs in the chart job of CI and in `make lint`.

Raising the main chart's budget is a change to this file and to the script in the same pull request, so it is always a reviewed decision.
