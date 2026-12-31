# Smaller chart packages

The published Helm charts are compressed harder: the main chart is about 4% smaller, which leaves more room below the size limit for embedding it in a k3s `HelmChart` or applying it with client-side Argo CD. Every file in the charts stays the same. [PR #1525](https://github.com/GameplanePanel/Gameplane/pull/1525)
