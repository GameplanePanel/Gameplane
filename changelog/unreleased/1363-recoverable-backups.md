# Backups stay restorable after a lost server, volume or cluster

Two servers whose first backups started together could break a new backup
repository for good; the operator now prepares a repository from one job at a
time. Finished backup and restore jobs are deleted after ten minutes, so a
deleted server's volumes are freed and a server with the same name can start;
read a job's logs before then. An uploaded backup now restores as the server's
own user, which fixes "permission denied" on storage such as k3s `local-path`.
The [disaster recovery runbook](../../docs/disaster-recovery.md) is corrected
and covers deleted servers, lost volumes and destroyed nodes. If you keep an
offline copy, replace it. [PR #1363](https://github.com/GameplanePanel/Gameplane/pull/1363)
