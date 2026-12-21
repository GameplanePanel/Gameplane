# MCP server applies label selectors and says when events were cut

In per-user mode the MCP server now applies `labelSelector` in
`list_gameplane_resources` and in `list_pods` with `server`. `list_events`
refuses a `fieldSelector` together with `server`, and says when the API
returned only the newest 100 events of a namespace. `propose_fix` no longer
blames netguard for image pull failures or matches "oom" inside other words.
[PR #1347](https://github.com/GameplanePanel/Gameplane/pull/1347)
