# Web image moves to the Debian nginx base

The dashboard (web) image is now built on `nginxinc/nginx-unprivileged:1.31` (Debian trixie) instead of the Alpine variant, with all Debian security updates applied at build time. Alpine has no fixed arm64 BusyBox for CVE-2026-38754 and four later CVEs. The image runs as the same user (uid 101) on the same port (8080), so no chart or values change is needed. The image is somewhat larger.

[PR #1320](https://github.com/GameplanePanel/Gameplane/pull/1320)
