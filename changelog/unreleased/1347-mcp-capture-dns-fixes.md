# MCP server, capture sidecar and DNS fixes

**MCP server:** In per-user mode the MCP server now applies `labelSelector` in
`list_gameplane_resources` and in `list_pods` with `server`. `list_events`
refuses a `fieldSelector` together with `server`, and says when the API
returned only 100 of a namespace's events. `propose_fix` no longer
blames netguard for image pull failures or matches "oom" inside other words.

**Network captures:** Node network captures no longer fail with "target
container identity changed" when a probe or exec process in the target
container exits. A capture that fails to start now removes its half-written
capture file.

**DNS:** A record removed from a hosted zone is no longer served, and a hosted
zone no longer gets stuck after a lost answer from the zone manager. OVH now
applies SRV targets and TTL-only changes correctly, and the zone check also
reads the zone. The zone manager serves zone transfers right after it starts,
signs truncated and REFUSED replies, and keeps backslashes in TXT records.

[PR #1347](https://github.com/GameplanePanel/Gameplane/pull/1347)
