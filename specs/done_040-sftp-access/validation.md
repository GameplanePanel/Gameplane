# Validation: spec 040 quickstart and live test

Results for [quickstart.md](quickstart.md) (task T055).

## Quickstart walk

The last walk ran on 2026-12-04 on master `7f261c7`, on a disposable single-cluster test install. Scenarios 1 to 9 had no failure.

Scenario 10 (a remote cluster) was not run there: it needs a second cluster. CI covers only its admin setup, not an SFTP login to a remote cluster (T052).

## Maintainer's live test

The maintainer tested SFTP live and confirmed on 2026-12-25 that the test was done and its problems reported. Whether it included a remote cluster was not said, so scenario 10 has no recorded result.

| Problem reported | Outcome |
|---|---|
| Removing many files was slow | fixed: GameplanePanel/sftp#12 and GameplanePanel/sftp#13, #1252, #1261 |
| `chown` failed, and the game could not write uploaded files | fixed: #1315, GameplanePanel/sftp#19 to GameplanePanel/sftp#21, #1316, #1318 |
| The session closed after a large transfer | the idle timeout (`sftp.idleTimeout`, 15 minutes by default) is the likely cause, not confirmed on that install; the server now logs why a session closed: GameplanePanel/sftp#23, #1324 |
| Deleting a world folder was refused with 403, and `level.dat_old` could not be written | fixed: #1329, GameplanePanel/sftp#25, #1330 |
