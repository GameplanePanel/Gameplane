# Breaking: only admins set a server's DNS public mappings

A user who could edit a server could point its DNS records at any address through `spec.networking.dns.publicMappings`. Adding, changing or removing a public mapping now needs the admin role, or every permission (`*`) on the server's namespace. Mappings that already exist stay in place, and other users can still edit the rest of the server. See [Public mappings](../../docs/dns.md#public-mappings). [PR #1402](https://github.com/GameplanePanel/Gameplane/pull/1402)
