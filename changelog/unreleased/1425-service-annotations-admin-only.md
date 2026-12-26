# Breaking: only admins set a server's service annotations

A user who could edit or create a server could use `spec.networking.serviceAnnotations` to make external-dns point a DNS name at any address. Adding, changing or removing these annotations now needs the admin role, and other users can no longer clone a server that has them. Annotations that already exist stay in place, and other users can still edit the rest of the server. See [Service annotations](../../docs/networking.md#service-annotations). [PR #1425](https://github.com/GameplanePanel/Gameplane/pull/1425)
