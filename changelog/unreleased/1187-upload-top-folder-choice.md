# Uploaded archives keep their top folder unless you choose otherwise

When every file of an uploaded plain archive sits in one folder (a zipped
`world` folder, for example), Gameplane no longer drops that folder silently.
The review step names the folder and asks whether to keep it on the data volume
or to use only its contents; you must pick one before confirming. API clients
send `dropTopFolder` to `POST /restores/{name}:confirm` for such an archive. The
`Restore` CRD gains two optional fields; nothing to do when upgrading. [PR #1187](https://github.com/GameplanePanel/Gameplane/pull/1187)
