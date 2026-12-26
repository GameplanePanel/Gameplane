# One CA and one certificate per part for the API, agents and DNS

Gameplane now has one CA per cluster (`gameplane-ca`) and one certificate for each part, issued and renewed by a small new Pod, `gameplane-pki`. An agent lets in only the API, the operator and the gateway, each on its own routes, and callers check that they reached the right server. The Helm chart no longer makes certificates, so Argo CD installs no longer need the two external Secrets, and the DNS add-on no longer needs `offlineCertificates`.

Upgrading needs no step. Running servers keep working on their old certificate and move by themselves; `kubectl -n gameplane-system get configmap gameplane-pki-legacy -o yaml` lists the ones that have not. Do not delete `gameplane-agent-ca` and `gameplane-agent-client` while `legacyDependents` is not empty. DNS record changes pause between upgrading the main chart and the DNS add-on. See [API to agent](../../docs/security.md#api--agent).
