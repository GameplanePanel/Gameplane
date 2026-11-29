# Game servers keep serving while their wake listener starts

An idle game behind a ClusterIP, NodePort or LoadBalancer stays reachable while the wake sentinel starts and the Service updates its endpoints. A player joining during that handoff cancels sleep. The server's idle status explains a delayed handoff. If you pin a custom sentinel image, update it with the operator so it includes the new `/sentinel-ready` probe. [PR #1162](https://github.com/GameplanePanel/Gameplane/pull/1162)
