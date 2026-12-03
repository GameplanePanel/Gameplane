# SFTP uploads from the OpenSSH `sftp` command no longer fail on fast links

A plain `put` with the OpenSSH `sftp` command could stop with "write remote:
Failure" on a fast connection, because the SFTP endpoint gave up when more
than 16 parts of the file arrived out of order. It now accepts the 64 parts
OpenSSH sends at once. The docs also explain that Ctrl-C during an OpenSSH
upload keeps the part already sent, while a dropped connection keeps nothing
([SFTP access](../../docs/sftp.md)). [PR #1224](https://github.com/GameplanePanel/Gameplane/pull/1224)
