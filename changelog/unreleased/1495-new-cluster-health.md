# New clusters no longer show as unhealthy right after you add them

A cluster added in the panel could show as Unhealthy with "kubeconfig secret not found" for up to two minutes, although its kubeconfig was saved. The operator now checks a cluster again as soon as its kubeconfig Secret appears or changes. Nothing to do on upgrade. [PR #1495](https://github.com/GameplanePanel/Gameplane/pull/1495)
