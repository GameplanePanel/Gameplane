# SFTP uploads from OpenSSH no longer fail on fast links

The SFTP endpoint now holds the full window of writes that the OpenSSH `sftp` client keeps in flight, so a plain `put` no longer aborts with `Failure` when chunks arrive out of order. Memory per transfer is unchanged. The endpoint also moves to `github.com/pkg/sftp` 1.13.13. [PR #1225](https://github.com/GameplanePanel/Gameplane/pull/1225)
