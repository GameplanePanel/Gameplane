# DNS hub and record managers in the chart

The chart can now install the DNS layer that publishes server hostnames: set `dns.enabled=true` and enable at least one manager under `dns.managers` (`cloudflare`, `ovh`, `hetzner`, `rfc2136` or the hosted `zone` manager). It is off by default and needs a dedicated control-plane namespace (`operator.controlPlaneNamespace`) for the provider credentials. Two new images, `dns-hub` and `dns-manager`, are published with each release. See [Install](../../docs/install.md). [PR #1196](https://github.com/GameplanePanel/Gameplane/pull/1196)
