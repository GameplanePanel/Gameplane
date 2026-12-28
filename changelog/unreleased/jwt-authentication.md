# Sign in through Cloudflare Access or another identity-aware proxy

If a proxy such as Cloudflare Access or Google IAP already guards the panel, Gameplane can now accept its sign-in, so there is no second login and no redirect. Set `api.jwt` in the Helm values; it is off by default. See [JWT authentication](https://github.com/GameplanePanel/Gameplane/blob/master/docs/jwt.md).
