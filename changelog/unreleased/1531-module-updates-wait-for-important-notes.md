# Automatic module updates wait before an important release note

A module installed without a fixed version still updates by itself, but it now
stops before a version whose release notes are marked important, or cannot be
read. It keeps running its current version until someone confirms. To confirm
from the command line, run
`kubectl patch module <name> --type merge -p '{"spec":{"acceptedVersion":"<version>"}}'`;
the module keeps following afterwards. Modules with a fixed `spec.version` and
modules without release notes behave as before. The metric
`gameplane_modules_held` counts the modules that wait.
See [Important release notes](../../docs/template-rollouts.md#important-release-notes).
[PR #1531](https://github.com/GameplanePanel/Gameplane/pull/1531)
