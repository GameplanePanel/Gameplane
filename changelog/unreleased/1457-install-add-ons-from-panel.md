# Install and upgrade add-ons from the panel

The main admin can now install and upgrade the seven official add-ons in Admin settings, Add-ons, instead of copying a command. It is off by default: set `addonInstaller.enabled=true` in the main chart. That adds a Pod with rights close to cluster admin, so read [the security notes](https://github.com/GameplanePanel/Gameplane/blob/master/docs/security.md#installing-add-ons-from-the-panel-optional) first. Each run is in the audit log, and the result is a normal Helm release. [PR #1457](https://github.com/GameplanePanel/Gameplane/pull/1457)
