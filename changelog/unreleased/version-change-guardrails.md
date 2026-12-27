# Risky game version changes ask first and back up the world

Saving an older game version, another loader or a version that cannot be compared in **Settings → Version** now asks for confirmation, because it can damage the world. By default Gameplane stops the server, takes a backup and changes the version only after the backup has succeeded. Without a backup you must confirm the risk. Changes made with `kubectl`, GitOps or the API are not checked. See [version changes that can damage the world](../../docs/custom-game-versions.md#version-changes-that-can-damage-the-world).
