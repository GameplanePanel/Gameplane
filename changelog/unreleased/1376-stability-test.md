# Stability test and first results

A new page, [Stability](../../docs/stability.md), shows how the operator, the
API and the agent hold up under steady use and after restarts of the Kubernetes
API server, the API and the operator. Nothing leaked or failed in the runs so
far, which were short. The test is included, and the new `stability` workflow
runs it for hours on demand. [PR #1376](https://github.com/GameplanePanel/Gameplane/pull/1376)
