# DNS zones and records in the API

Admins can connect DNS zones and manage their records through new `/dns` routes of the API: add a zone for Cloudflare, OVH, Hetzner, an RFC 2136 server or a zone hosted by Gameplane, add or edit records by hand, and import a zone file once. The routes do nothing until DNS is turned on in the Helm chart. [PR #1191](https://github.com/GameplanePanel/Gameplane/pull/1191)
