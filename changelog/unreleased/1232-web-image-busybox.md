# Web image ships patched BusyBox

The dashboard (web) image now upgrades `busybox`, `busybox-binsh` and `ssl_client` to 1.37.0-r32, fixing CVE-2026-140044 that its nginx Alpine base image still carries.

[PR #1232](https://github.com/GameplanePanel/Gameplane/pull/1232)
