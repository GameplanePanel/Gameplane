# Breaking: metrics need the monitoring certificate

Every metrics port of Gameplane (operator, API, agents, relays, SFTP, DNS hub and telemetry receiver) now speaks HTTPS and answers only to one certificate, which opens nothing else. The monitoring add-on asks for that certificate and sets up its monitors with it.

- **With the `gameplane-monitoring` add-on:** upgrade it, and every add-on with `serviceMonitor.enabled`, right after the main chart. Its PodMonitors move from the games namespace to the release namespace, so a Prometheus that looks only at the games namespace must look there too.
- **With your own scrape settings:** they stop working until you add the certificate. See [Your own scrape settings](../../docs/monitoring.md#your-own-scrape-settings).
- **Servers that run during the upgrade** are not scraped until their next restart.
- **Relays:** metrics moved from port 8091 to 9092, and `/status` on 8091 is gone.
- **Telemetry receiver:** metrics moved from the dashboard port to port 9090 and no longer need the dashboard token.

New alerts tell you when a certificate is not renewed, when the certificate authority nears its end, when a part keeps refusing a caller, and when servers still use a certificate from before the upgrade. The Overview dashboard shows the time left on each certificate.
