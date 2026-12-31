# Choose the storage of a new game server

The New Server wizard has a **Storage class** dropdown with the storage classes
of the chosen cluster, so a server can go on an HDD while the default stays a
small SSD. Leaving it on **Default** works as before. Settings → Resources now
shows the storage a server's data is really on, read-only, because changing the
name never moved any data. Volumes added to a server later, and servers restored
from a volume snapshot, use the storage of the server's data. On a registered
cluster the dropdown needs
[one optional permission](https://github.com/GameplanePanel/Gameplane/blob/master/docs/gateway-install.md#remote-inventory-permissions);
without it you type the name.
[PR #1537](https://github.com/GameplanePanel/Gameplane/pull/1537)
