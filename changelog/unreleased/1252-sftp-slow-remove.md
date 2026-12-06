# Faster SFTP removes of many files

Removing many files over SFTP (such as `rm *` in a mods folder with hundreds of files) no longer checks each file through the API before the first delete. The SFTP endpoint now reuses its own folder listing for those checks, so a glob costs one API call per file instead of three, and files start disappearing right after the listing. Another client's changes can show in `stat` up to 5 seconds late. [PR #1252](https://github.com/GameplanePanel/Gameplane/pull/1252)
