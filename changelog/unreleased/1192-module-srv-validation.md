# gp-module checks SRV entries in templates

`gp-module validate` now checks the `spec.srv` entries of a module template (service label, protocol and port name), so a wrong SRV entry is caught before the module is published. See [DNS SRV records](../../docs/module-authoring.md). [PR #1192](https://github.com/GameplanePanel/Gameplane/pull/1192)
