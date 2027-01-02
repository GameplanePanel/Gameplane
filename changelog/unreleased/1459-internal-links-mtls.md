# Breaking: no plain HTTP between Gameplane's own parts

The dashboard's web server, the SFTP endpoint, the audit syslog bridge and the telemetry receiver now talk to the API over mTLS, each with its own certificate, and each receiver lets in only the parts that need it. The dashboard's Service serves HTTPS on port 443. The only plain ports left answer health checks with `ok` or `not ok`.

Before you upgrade:

- **ingress-nginx:** nothing to do. **Another Ingress controller or a Gateway:** tell it that the dashboard speaks HTTPS, or it answers with an error after the upgrade. See [HTTPS between the Ingress controller and the dashboard](../../docs/networking.md#https-between-the-ingress-controller-and-the-dashboard).
- **`kubectl port-forward`:** use `svc/gameplane-web 8443:443` and `https://localhost:8443`.
- **Docker Compose panel:** it now serves HTTPS on `127.0.0.1:8443` instead of HTTP on `127.0.0.1:8080`. Change your reverse proxy. See [Reverse proxy](../../docs/standalone-panel.md#reverse-proxy).
- **Add-ons:** upgrade SFTP, the syslog bridge and the telemetry receiver right after the main chart. Until then SFTP sign-ins fail, and audit events and usage reports wait.
- **Telemetry receiver dashboard:** it moved to port 8444 over HTTPS, and the public summary moved there too.
