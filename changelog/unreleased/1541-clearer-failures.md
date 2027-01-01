# Clearer messages when something fails

- A module that could not be installed now says why on its card.
- Creating a server on a cluster without a game template now says that no game is installed there, instead of calling the cluster unavailable.
- Kubernetes refuses to delete a `GameTemplate` that a game server still uses, from the dashboard API, `kubectl` and GitOps tools alike. Delete its servers first. If you delete both at once, the template may need a second try once the server is gone.
- A backup that cannot start because the server's data volume is missing or has no storage now names that volume.
- Combined server, backup and schedule lists are marked as partial when a cluster you may read does not answer, instead of leaving it out silently.

[PR #1541](https://github.com/GameplanePanel/Gameplane/pull/1541)
