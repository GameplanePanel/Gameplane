# Web image ships patched OpenSSL

The dashboard (web) image now upgrades `libcrypto3` and `libssl3` past 3.5.9-r0, fixing CVE-2026-124709 (a denial of service in QUIC stream handling) that its nginx Alpine base image still carries.

[PR #1217](https://github.com/GameplanePanel/Gameplane/pull/1217)
