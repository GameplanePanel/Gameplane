# Game version in backup downloads, and servers named like a Service start again

A downloaded backup of a server's main volume now names the template revision
and game version it was taken from, so an upload can show the version and warn
about an older one. Game pods no longer receive Kubernetes service link
variables: a server named `mc` received `MC_PORT=tcp://…`, which the Minecraft
image read as its own setting, and never started. Running servers pick this up
the next time they are stopped and started. [PR #1222](https://github.com/GameplanePanel/Gameplane/pull/1222)
