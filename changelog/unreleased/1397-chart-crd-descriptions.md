# The chart's CRDs carry shorter field descriptions

The CRDs that the chart's `crd-apply` hook installs now keep only the first sentence of each field description, which makes the packaged chart about 30 kB smaller and keeps it embeddable in a k3s `HelmChart`. `kubectl explain` on Gameplane kinds shows that one sentence for each field; validation and defaults are unchanged. The `gameplane-crds` chart still has the full descriptions. [PR #1397](https://github.com/GameplanePanel/Gameplane/pull/1397)
