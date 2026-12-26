# A failed backup keeps the reason after its job is gone

A failed backup now shows why its worker stopped, such as `restic exited 12`
for a wrong repository password, in its status message. Before, the message
only said that the job failed, and the job's logs are deleted after ten
minutes. The [monitoring guide](../../docs/monitoring.md) explains the exit
codes, and the backup and restore alerts no longer depend on job logs.
[PR #1381](https://github.com/GameplanePanel/Gameplane/pull/1381)
