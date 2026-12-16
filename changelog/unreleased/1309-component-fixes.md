# Audit syslog bridge, packet capture and DNS fixes

**Audit syslog bridge:** each forwarded event now gets 10 seconds in total to reach the syslog server; past that the bridge answers the sender with HTTP 502 instead of waiting. Gameplane's API already stops waiting after 5 seconds, so this only changes things for other programs that post to the bridge. The bridge docs no longer say events are forwarded verbatim: surrounding whitespace is trimmed and control characters become spaces, as before.

**Packet capture:** when the capture sidecar shuts down, or a second stop request arrives while a capture is already stopping, it now waits for the in-flight capture to finish writing its file instead of not waiting at all (with no time limit on shutdown, and up to 5 seconds for a second stop). In the usual case an exiting sidecar no longer cuts a capture file short and a second stop no longer reports the capture as still `running`. For files that take longer to close, see the next entry.

**DNS:** when a DNS manager comes back and the hub's recovery fails (for example a hosted zone resend is refused), the hub now retries it on every later health answer instead of dropping it, and one zone that fails no longer stops the recovery of the others. A zone deleted and created again under the same name is treated as a new zone: it gets its own write test and never reuses the old zone's provider credentials. The hub and provider managers also drop what they cached for removed zones.

[PR #1309](https://github.com/GameplanePanel/Gameplane/pull/1309)
