# Failed backup archive exports now say what restic reported

When a backup archive download failed while the archive was being built, the export's status message only gave the symptom, such as "invalid tar header". It now also carries restic's exit error and the end of its error output, so the cause is visible on the BackupExport. The text sent to the person downloading is unchanged. Nothing to configure. [PR #1167](https://github.com/GameplanePanel/Gameplane/pull/1167)
