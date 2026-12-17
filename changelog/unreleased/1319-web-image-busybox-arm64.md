# Web image on arm64 ships BusyBox 1.38.0

The arm64 dashboard (web) image now installs `busybox`, `busybox-binsh` and `ssl_client` 1.38.0 from Alpine 3.25, because Alpine 3.24 has no fixed 1.37.0 build for arm64 yet. This fixes CVE-2026-38754 on arm64; amd64 keeps BusyBox 1.37.0-r33 or later from Alpine 3.24.

[PR #1319](https://github.com/GameplanePanel/Gameplane/pull/1319)
