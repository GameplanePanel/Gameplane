# Check the identity of your frp server

A new optional GameServer setting, `spec.networking.tunnel.frp.caCertificate`,
makes an frp tunnel connect only to a server with a certificate you trust.
Without it, the connection is encrypted but anyone who can redirect it, for
example through DNS, can pose as your frp server. Existing tunnels keep working
unchanged; to turn the check on, give your frp server its own certificate as
described in [Tunnels](../../docs/tunnels.md#3-check-the-frp-servers-identity-recommended). [PR #1409](https://github.com/GameplanePanel/Gameplane/pull/1409)
