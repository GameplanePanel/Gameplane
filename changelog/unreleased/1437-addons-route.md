# Add-on charts: install record and add-ons list

The chart now publishes a record of the install (`gameplane-install`) that the coming add-on charts read, and the API lists the seven add-ons with their state and install command at `GET /admin/addons` (admins only). Add-ons use the panel's image pull secrets unless they set their own. No setting changes and nothing to do on upgrade. [PR #1437](https://github.com/GameplanePanel/Gameplane/pull/1437)
