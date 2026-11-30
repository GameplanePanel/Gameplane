# Modpack fixes: Modrinth loader filter, changes on a hung server

The version picker of a Modrinth modpack listed every version of the pack on
the server's Minecraft version, whatever its loader, so a Forge server was
offered Fabric-only versions that could not start. The list now holds only the
versions for the server's own loader. Turn on "All loaders" to see the others
with the server version each one needs.

A modpack install, version change or Remove no longer stays on "Applying"
when the server's current pod hangs without becoming ready: the operator now
replaces that pod so the change goes through, where before you had to stop and
start the server. [PR #1173](https://github.com/GameplanePanel/Gameplane/pull/1173)
