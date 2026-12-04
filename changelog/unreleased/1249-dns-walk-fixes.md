# DNS: zone counts, faster "Manager unreachable" and no stale DNS status

A DNS zone at a provider now shows how many records Gameplane owns in it and when it last changed, updated after every record change; before, both kept the values from when the zone was added. A stopped DNS manager now shows as "Manager unreachable" within 2 minutes, as documented, instead of after up to 2 and a half minutes. After DNS is turned off for the cluster, game servers no longer keep the DNS status and reason from when it was on. [PR #1249](https://github.com/GameplanePanel/Gameplane/pull/1249)
