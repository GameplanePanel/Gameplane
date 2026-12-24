# The chart's CRDs no longer carry field descriptions

The CRDs that the chart's `crd-apply` hook installs are now shipped without field descriptions, which makes the packaged chart a third smaller and keeps it embeddable in a k3s `HelmChart`. `kubectl explain` on Gameplane kinds then lists fields and types without help text; validation and defaults are unchanged. The `gameplane-crds` chart still has the descriptions. [PR #1397](https://github.com/GameplanePanel/Gameplane/pull/1397)
