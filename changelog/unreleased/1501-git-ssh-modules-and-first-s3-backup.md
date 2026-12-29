# Git module sources over SSH and first backups to a new S3 bucket work

A module source that reads a Git repository over SSH with `known_hosts` always
failed with "read-only file system", because the operator had nowhere to write
a temporary file. The first backup to an S3 bucket that did not exist yet
waited for many minutes; Gameplane now creates the bucket right away when the
credentials allow it. You do not need to change anything.
