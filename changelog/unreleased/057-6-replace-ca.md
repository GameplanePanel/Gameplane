# Replace the install's certificate authority without downtime

One command replaces the authority behind every certificate between Gameplane's parts: `kubectl -n gameplane-system annotate secret gameplane-ca gameplane.local/replace-ca=start --overwrite`. It takes about 11 minutes and restarts neither the panel nor a game server. Use it when somebody may have read a key. The ConfigMap `gameplane-pki-status` shows the step. The same guide covers an authority of your own. See [certificates.md](../../docs/certificates.md).

Certificates of game servers that run for months without a change are now renewed on time as well.
