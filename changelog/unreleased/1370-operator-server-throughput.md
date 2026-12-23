# The operator keeps up with more running servers

The operator now works on 8 game servers at once instead of one, and no longer
lists every pod in the namespace on each pass. In the benchmark, chart
defaults kept up with 250 running servers instead of 100, and limits of 2 CPU
and 1Gi kept up with 500. Above about 250 servers, raise
`operator.resources.limits`: the operator uses more memory after a restart
than before. See [Scalability](../../docs/scalability.md). [PR #1370](https://github.com/GameplanePanel/Gameplane/pull/1370)
