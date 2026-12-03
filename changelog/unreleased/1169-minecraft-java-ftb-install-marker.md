# minecraft-java 2.13.1 declares the FTB install marker

The bundled minecraft-java module now lists `.ftb-installed` under
`modpacks.installMarkers` for FTB packs. Together with the operator change in
[PR #1154](https://github.com/GameplanePanel/Gameplane/pull/1154), an FTB pack
whose mods folder is empty is installed again on the next start. FTB servers
restart once when the new module version reaches them. [PR #1169](https://github.com/GameplanePanel/Gameplane/pull/1169)
