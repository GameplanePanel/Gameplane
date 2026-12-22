# CurseForge modpacks install on custom Minecraft versions

Minecraft Java servers on a custom version could fail to install a CurseForge modpack: some mods with a file ID of 10,000,000 or more got a `403 Forbidden` and the server restarted in a loop. The custom version images now carry the fixed installer (`minecraft-java` 2.16.2). Servers on a custom version get a new image when the module updates. [PR #1352](https://github.com/GameplanePanel/Gameplane/pull/1352)
