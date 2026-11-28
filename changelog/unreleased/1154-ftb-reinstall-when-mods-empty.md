# FTB modpacks install again when the mods folder is empty

An FTB pack could start with an empty mods folder and crash on missing mods
after the pack was removed and installed again at the same version, or after
the server version was changed. Templates can now list the image's install
marker files (`modpacks.installMarkers`); Gameplane deletes them before a start
when the mods folder is empty, so the pack is installed again. The fix needs
the minecraft-java module 2.13.1, and FTB servers restart once when that module
version arrives. See [Mod registry](../../docs/module-authoring.md). [PR #1154](https://github.com/GameplanePanel/Gameplane/pull/1154)
