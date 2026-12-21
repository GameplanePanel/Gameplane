# Node captures no longer fail when a short-lived process exits

Node network captures no longer fail with "target container identity changed"
when a probe or exec process in the target container exits. A capture that
fails to start now removes its half-written capture file.
[PR #1347](https://github.com/GameplanePanel/Gameplane/pull/1347)
