# Breaking: some module digests change, with fixes for access, mods, backups and sign-in

A primary admin can now revoke access on an offline cluster through the API, SSO users with colliding names can sign in, and removing a modpack or cancelling an install no longer deletes mods you added by hand. A brief Kubernetes API failure no longer aborts a backup or restore, catalog installs work for Thunderstore, uMod, Hangar and Factorio, and Docker Hub pull secrets work for private modules and themes. In the dashboard, uploads, log views, network lists and the module builder no longer lose or repeat content.

The digest of a module or theme whose files sit at the root of a `local` or `http` source left out the first letter of each file name, and is now computed like every other bundle. Modules without a pin are pulled again once. If you pin such a module with `Module.spec.digest`, copy the new digest from the catalog, or its next install stops with `DigestMismatch`. OCI, git, uploaded and subfolder modules keep their digest.

On upgrade, servers whose template has a config file path starting with a dot restart once, and so do servers on a custom template that sets `applyOnRestart` on the RCON password. [PR #1543](https://github.com/GameplanePanel/Gameplane/pull/1543)
