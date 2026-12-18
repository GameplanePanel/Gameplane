# Left 4 Dead 2 module: duplicate query port removed

The Left 4 Dead 2 module (1.0.1) no longer declares a separate `query` port: it was a second, unadvertised 27015/UDP entry, and the server answers Steam queries on the game port anyway, so nothing players or the server browser see changes. A port override named `query` on a Left 4 Dead 2 server no longer applies. The module repository's CI now also runs `gp-module validate` on every module. [PR #1323](https://github.com/GameplanePanel/Gameplane/pull/1323)
