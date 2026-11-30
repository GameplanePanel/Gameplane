# Refused security overrides show as pending in restricted mode

With `podSecurity.enforceRestricted: true`, saving a security override that
restricted mode refuses on a running server (for example "use image default"
for the run-as user) marked the server failed but left its security status
stale. The status now shows the saved value as waiting for the next restart,
next to the values the server still runs with. Nothing to do on upgrade.
[PR #1174](https://github.com/GameplanePanel/Gameplane/pull/1174)
