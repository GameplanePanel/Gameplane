# Theme sources finish syncing on slow connections

A sync of a theme source that took longer than two minutes saved nothing and started again at once, so the catalog was never updated and the registry got the same requests over and over. Each theme is now saved as soon as it is checked. A sync that runs out of time says how many themes are left and continues with them at the next sync. Themes that did not change are no longer downloaded again, and registry logins are reused, for module sources too.

[PR #1556](https://github.com/GameplanePanel/Gameplane/pull/1556)
