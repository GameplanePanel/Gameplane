# DNS records for dual-stack servers

A game server whose load balancer or node has both an IPv4 and an IPv6 address
now gets both an A and an AAAA record for its hostname. Before, only the first
address was published. [PR #1202](https://github.com/GameplanePanel/Gameplane/pull/1202)
