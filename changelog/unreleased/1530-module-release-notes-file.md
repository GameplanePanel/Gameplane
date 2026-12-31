# Modules can carry release notes

A module can now ship a `changelog.yaml` with a note for each version, and can
mark a note as important. `gp-module init` writes the first note,
`gp-module package` and `push` include the file, and `gp-module validate` warns
when the current version has no note and fails when the file is damaged. Older
Gameplane versions ignore the file. See
[Release notes](../../docs/module-authoring.md#release-notes-changelogyaml).
[PR #1530](https://github.com/GameplanePanel/Gameplane/pull/1530)
