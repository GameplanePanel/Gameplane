# Capture sidecar and DNS images updated for GO-2026-7051

The capture sidecar and the DNS hub and record manager images now use `golang.org/x/net` v0.64.0, which fixes excessive CPU use when handling crafted internationalised domain names (GO-2026-7051). No action is needed beyond upgrading. [PR #1275](https://github.com/GameplanePanel/Gameplane/pull/1275)
