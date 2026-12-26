# The dashboard shows the port of a NodePort server without a hostname

A NodePort server with no hostname, on a node with no external IP, showed only
"—" as its External Address. The Overview tab now shows the assigned port and
says to set a hostname to get the full address. See
[Connecting to a NodePort server](../../docs/networking.md#connecting-to-a-nodeport-server). [PR #1361](https://github.com/GameplanePanel/Gameplane/pull/1361)
