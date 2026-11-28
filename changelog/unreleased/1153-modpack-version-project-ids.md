# Fixed the version list of FTB and CurseForge modpacks

Choosing a version for an FTB or CurseForge modpack in the Modpacks tab failed
with a 502 error, because the dashboard asked for the versions by the pack's
slug and both registries only list versions by numeric id. The dashboard now
sends the FTB pack id, and the API resolves a CurseForge slug to its id first.
[PR #1153](https://github.com/GameplanePanel/Gameplane/pull/1153)
