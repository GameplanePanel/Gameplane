# DNS hub and record managers in the chart

The chart can now install the DNS layer that publishes server hostnames: set `dns.enabled=true` and enable at least one manager under `dns.managers` (`cloudflare`, `ovh`, `hetzner`, `rfc2136` or the hosted `zone` manager). It is off by default. Provider credentials are kept in a namespace of their own that the chart creates (the control-plane namespace plus `-dns`). Two new images, `dns-hub` and `dns-manager`, are published with each release. See [Install](../../docs/install.md). [PR #1196](https://github.com/GameplanePanel/Gameplane/pull/1196)
