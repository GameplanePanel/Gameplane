# Audit syslog bridge: 10-second limit per forwarded event

The audit syslog bridge now gives each forwarded event 10 seconds in total to reach the syslog server; past that it answers the sender with HTTP 502 instead of waiting. Gameplane's API already stops waiting after 5 seconds, so this only changes things for other programs that post to the bridge. The bridge docs no longer say events are forwarded verbatim: surrounding whitespace is trimmed and control characters become spaces, as before. [PR #1309](https://github.com/GameplanePanel/Gameplane/pull/1309)
