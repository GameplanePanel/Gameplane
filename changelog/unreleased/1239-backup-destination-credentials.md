# SFTP, S3, B2 and Azure backup destinations can sign in

Backup destinations now take what restic needs to reach the repository. An
`sftp:` destination takes an SSH private key (without a passphrase) and the
server's `known_hosts` lines; Gameplane only connects to a host key listed
there. `s3:`, `b2:` and `azure:` destinations take their access keys, which
the backup, restore and download jobs now receive; before, these jobs only
got the repository address and password, so SFTP never worked and S3, B2 and
Azure only worked where the cluster granted access by itself. Save existing
destinations again in the dashboard with their keys. [PR #1239](https://github.com/GameplanePanel/Gameplane/pull/1239)
