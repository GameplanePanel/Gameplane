# The operator keeps up with 1000 running servers

The operator no longer recounts a template's servers on every agent heartbeat,
and after a restart it lists the pods of a namespace once instead of once per
server. In the benchmark, chart defaults kept up with 500 running servers
instead of 250, and limits of 2 CPU and 1Gi kept up with 1000: a new server
took 24 s instead of about 3 minutes, and the operator's memory after a
restart peaked at 240 MiB instead of 513 MiB. With chart defaults the API now
reaches its memory limit before the operator does, between 500 and 1000
servers. See [Scalability](../../docs/scalability.md). [PR #1384](https://github.com/GameplanePanel/Gameplane/pull/1384)
