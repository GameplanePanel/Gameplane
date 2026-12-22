# DNS hosted zones and providers apply record changes correctly

A record removed from a hosted zone is no longer served, and a hosted zone no
longer gets stuck after a lost answer from the zone manager. OVH now applies SRV
targets and TTL-only changes correctly, and the zone check also reads the zone.
The zone manager serves zone transfers right after it starts, signs truncated
and REFUSED replies, and keeps backslashes in TXT records.
[PR #1347](https://github.com/GameplanePanel/Gameplane/pull/1347)
