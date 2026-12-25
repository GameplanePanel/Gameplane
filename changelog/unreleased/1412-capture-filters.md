# Network capture filters record exactly what they say

A capture filter with `not`, `!`, `&&`, `||` or a mix of `and` and `or` could record the wrong traffic without an error: `tcp and not (port 25575 or port 8443)` recorded only those two ports. These filters now work as in `tcpdump`. If you shared a capture made with such a filter, check what it holds.
The default filter also works for servers that advertise 13 or more ports, and IPv6 networks such as `2001:db8::/64` are accepted. Host names, port names and byte tests such as `tcp[13] = 2` are now refused with an error: use an IP address or a port number. [PR #1412](https://github.com/GameplanePanel/Gameplane/pull/1412)
