# Source-chart installs default to rolling edge images

With `image.tag` empty, the checkout chart selects `:edge` and pulls those
images on each container start. This default tracks current `master`. For a
release checkout, set `image.tag` to that release tag. For an older commit,
pin images built from that commit. Published OCI charts select their matching
release images automatically.
[Source checkout instructions](../../docs/install.md#install-from-a-source-checkout) · [PR #1165](https://github.com/GameplanePanel/Gameplane/pull/1165)
