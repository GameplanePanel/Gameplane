# Breaking: source-chart installs require an explicit image tag

When installing or upgrading from a Git checkout, set `image.tag` to a build
from that revision. Use `make images` and `make dev-push` to build and push
the full component set to your registry. Published OCI charts still select
their matching release images automatically.
[Source checkout instructions](../../docs/install.md#install-from-a-source-checkout) · [PR #1165](https://github.com/GameplanePanel/Gameplane/pull/1165)
