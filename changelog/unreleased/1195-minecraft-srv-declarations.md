# Minecraft modules declare their SRV record

The minecraft-java (2.14.0) and minecraft-proxy (1.1.0) modules now declare the `_minecraft._tcp` SRV record for their game port. With DNS publishing enabled and a DNS hostname on the server, players join with the bare hostname, whatever port the server is published on. Without DNS publishing nothing changes. [PR #1195](https://github.com/GameplanePanel/Gameplane/pull/1195)
