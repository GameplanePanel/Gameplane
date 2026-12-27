# OVH SRV records work, and hosted DNS zones survive an upgrade

SRV records published at OVH pointed at a host name with the zone in it twice, so players could not join through them. Gameplane now writes them correctly and replaces the wrong ones after the upgrade; you don't have to do anything. A DNS zone hosted by Gameplane could also stay empty after an upgrade until one of its records changed; it is now sent again within about 30 seconds. [PR #1446](https://github.com/GameplanePanel/Gameplane/pull/1446)
