# Modules of any game can use features that only Minecraft Java had

A module can now declare four things that the panel knew only for Minecraft Java: the replies that prove saving is paused, so its backups pause the game (`capabilities.quiesce.replies`); its Java memory settings (`jvm`); the mod loaders its modpacks fit (`modpacks.loaders`); and the file with its operators (`capabilities.players.operators`). See [module-authoring.md](../../docs/module-authoring.md).

The Modpacks tab now appears on modded Valheim servers for everyone who may browse mods. Minecraft Java servers work as before, also with an older module version. [PR #1468](https://github.com/GameplanePanel/Gameplane/pull/1468)
