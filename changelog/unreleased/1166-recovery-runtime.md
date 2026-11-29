# Breaking: rollout canaries require installed game-build evidence

All-data backups now record the observed game image and the installed build
when available. Restore stops before writing on a known mismatch. Backups made
before this version still restore, with runtime compatibility reported as
`Unknown` when the backup has no runtime record. Take a fresh stopped backup
and rehearse with a module that exposes its installed build before certifying
rollback or promoting a fleet with the updated canary.
[Recovery instructions](../../docs/operator-operations.md) · [PR #1166](https://github.com/GameplanePanel/Gameplane/pull/1166)
