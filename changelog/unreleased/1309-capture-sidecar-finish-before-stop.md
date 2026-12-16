# Packet capture: stopping waits for the capture file to be written

When the capture sidecar shuts down, or a second stop request arrives while a capture is already stopping, it now waits for the in-flight capture to finish writing its file (up to 5 seconds). An exiting sidecar no longer cuts a capture file short, and a second stop no longer reports the capture as still `running`. [PR #1309](https://github.com/GameplanePanel/Gameplane/pull/1309)
