# SFTP log says why a session closed

The SFTP pod's `ssh session closed` log line now gives the reason (idle
timeout, revoked, not confirmed by the API, refused by the API, server
shutdown or client closed) and how long the session lasted. A client that
sits at the `sftp>` prompt longer than `sftp.idleTimeout` (default 15m) is
closed as `idle timeout`; a client keepalive shorter than that timeout, such as
`sftp -o ServerAliveInterval=60` with the default, keeps it open. See
[SFTP access](https://github.com/GameplanePanel/Gameplane/blob/master/docs/sftp.md). [PR #1324](https://github.com/GameplanePanel/Gameplane/pull/1324)
