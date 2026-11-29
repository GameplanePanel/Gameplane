# Capture downloads no longer fail when one connection attempt is dropped

Downloading a network capture could fail with "capture sidecar is unreachable" (504) when the first connection to the capture sidecar was dropped. The API now retries the connection for up to 15 seconds before giving up. Nothing to configure. [PR #1168](https://github.com/GameplanePanel/Gameplane/pull/1168)
