# Capture sidecar and DNS images updated for GO-2026-7051

The capture sidecar and the DNS hub and record manager images now use `golang.org/x/net` v0.64.0, which fixes excessive CPU use when handling crafted internationalised domain names (GO-2026-7051). Upgrading the chart is enough unless you set a `repository` or `tag` for the capture sidecar, DNS hub or DNS manager images: `--reuse-values` keeps those pins, so update them to a release that includes this fix or remove them (see [Upgrading](../../docs/install.md#upgrading)). [PR #1275](https://github.com/GameplanePanel/Gameplane/pull/1275)
