# Contract: the size limits (spec 058)

Two Kubernetes limits make a chart impossible to install. Every published chart is measured against both.

| Measured | Limit | Warning from | Why |
|---|---:|---:|---|
| Package (`.tgz`) | 196,608 bytes | 166,608 | A k3s `HelmChart` with embedded content, or a client-side apply by Argo CD, stores the package as base64 (one third larger) in an annotation, and Kubernetes limits annotations to 262,144 bytes |
| Release Secret | 1,048,576 bytes | 891,289 | Helm stores the chart, the values and the rendered manifests of a release, gzip then base64, in one Secret |

The package warning is the limit minus the 30,000 bytes of SC-001, about 85%. The release warning is the same share. The release Secret is computed from a client-side dry run with each chart's lint values. For the main chart it was within 0.1% of the Secret that a real install wrote (357,432 against 357,560 bytes, Helm 4.3.1).

`hack/check-chart-size.sh` packages each chart as the release does and prints its sizes, the share of each limit used and its state: ok, close or too big.

Every published package goes through `hack/compress-charts.sh` after `helm package`. It applies the strongest gzip level and changes nothing inside the archive. The size check and the add-on installer image do the same, so the size reported here is the size that is published.

- **Pull requests** run it with `--warn-only` in the `chart render` job, which posts the table as a comment. A size never fails a pull request.
- **The release** runs it without that flag in its first job, `chart sizes`. A chart over a limit fails the release before any image, chart or module bundle is published. A chart that is only close does not.

Changing a limit is a change to this file and to the script in the same pull request, so it is always a reviewed decision.
