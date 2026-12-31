# Smaller chart packages

The published Helm charts are smaller: the main chart shrinks by about 11%, which leaves more room below the size limit for embedding it in a k3s `HelmChart` or applying it with client-side Argo CD. What the charts install and their settings do not change. The developer comments inside the templates (`{{/* ... */}}`) are now only in Git, not in the package; `values.yaml` keeps all of its comments. [PR #1525](https://github.com/GameplanePanel/Gameplane/pull/1525)
