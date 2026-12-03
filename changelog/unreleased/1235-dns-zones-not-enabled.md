# DNS zones page shows "not enabled" instead of "forbidden"

On a cluster where the DNS layer is off (`dns.enabled=false`, the default), the DNS zones page
said "Could not load the zones of <cluster>: forbidden" even for an admin. It now treats that
cluster as having no DNS layer, like a cluster without the DNS resources. [PR #1235](https://github.com/GameplanePanel/Gameplane/pull/1235)
