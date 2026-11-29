# Recover autosave before releasing a backup's lifecycle owner

The operator checks the original game process when a backup still owes an autosave resume, even if the backup carries an old completion marker. The panel and Kubernetes admission protect the operator's lifecycle annotations on backups and restores. [PR #1158](https://github.com/GameplanePanel/Gameplane/pull/1158)
