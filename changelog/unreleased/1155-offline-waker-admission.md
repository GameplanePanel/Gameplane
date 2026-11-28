# Offline Helm renders include the wake-only admission policy

Applying manifests from `helm template` now installs the policy and binding that restrict a wake proxy to requesting a wake for its game server. Re-render and apply the chart to update an existing offline-rendered installation. [Argo CD delivery guide](../../docs/argocd.md) · [PR #1155](https://github.com/GameplanePanel/Gameplane/pull/1155)
