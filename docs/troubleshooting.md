# Troubleshooting

Start from what you see, follow the tree to a branch, and run the checks in
that branch's section. The commands assume the default namespaces:
`gameplane-system` for the panel and `gameplane-games` for servers.

Before you change anything, save the evidence. Later retries often hide the
first error.

```sh
kubectl -n gameplane-games get gameserver <server> -o yaml > server.yaml
kubectl -n gameplane-games get events --sort-by=.lastTimestamp > events.txt
kubectl -n gameplane-system logs deploy/gameplane-operator --since=1h > operator.log
kubectl -n gameplane-system logs deploy/gameplane-api --since=1h > api.log
```

## Decision tree

```mermaid
flowchart TD
  start["What is wrong?"] --> panel{"Can you open the dashboard and sign in?"}
  panel -- "Page does not load" --> p1["Panel is unreachable"]
  panel -- "Sign-in fails or loops" --> p2["Cannot sign in"]
  panel -- yes --> server{"Is the server Running?"}
  server -- "Pending" --> s1["Server stays Pending"]
  server -- "Starting for a long time" --> s2["Server stays Starting"]
  server -- "Failed or restarting" --> s3["Server fails or crashes"]
  server -- yes --> use{"What does not work?"}
  use -- "Players cannot connect" --> u1["Players cannot connect"]
  use -- "Console, files or metrics are empty" --> u2["Console, files or status missing"]
  use -- "Backup or restore fails" --> u3["Backup or restore fails"]
  use -- "A game is missing from the catalog" --> u4["Module catalog problems"]
  start --> upg["A helm upgrade failed"] --> u5["Upgrade fails"]
```

## Panel is unreachable

1. `kubectl -n gameplane-system get pods`. All of `gameplane-api`,
   `gameplane-web` and `gameplane-operator` should be Running and Ready.
2. API Pod not Ready: its readiness probe checks the database.
   `kubectl -n gameplane-system describe pod -l app.kubernetes.io/name=gameplane-api`
   and read the API log. With PostgreSQL, check the database and the DSN
   Secret. See [API database readiness](install.md#api-database-readiness)
   and [database outage](panel-recovery.md#database-outage).
3. API Pod Pending: its data volume could not be bound.
   `kubectl -n gameplane-system get pvc`.
4. Pods are healthy but the page does not load:
   `kubectl -n gameplane-system get ingress` and check that the host matches
   `ingress.host`, that the ingress class exists in your cluster, and that the
   TLS Secret `gameplane-tls` exists when `ingress.tls` is on.

Games keep running while the panel is down.

### Bundled PostgreSQL database

With `api.db.driver=postgres` and no connection of your own, the panel's
database is the CloudNativePG `Cluster` `gameplane-db` in the release
namespace ([Database](install.md#database)). Start with
`kubectl -n gameplane-system get clusters.postgresql.cnpg.io gameplane-db` and
`kubectl -n gameplane-system get pods -l cnpg.io/cluster=gameplane-db`.

| What you see | Cause and fix |
| --- | --- |
| The install stops with "The panel database needs CloudNativePG 1.30 or newer" | CloudNativePG is missing or too old. Install it first ([Database](install.md#database)), or set `api.db.driver=sqlite`. Nothing was created. |
| Database Pods stay Pending | Their volumes could not be bound, or no node has room. `kubectl -n gameplane-system get pvc -l cnpg.io/cluster=gameplane-db`, then check the StorageClass (`api.db.bundled.storage.storageClassName`) and the Pod events. |
| The `Cluster` exists but nothing happens to it, and no Pod is created or repaired | CloudNativePG is not running. `kubectl -n cnpg-system get pods`. The copies that run keep serving the panel, but a lost copy is not replaced until CloudNativePG is back. |
| The panel reads but cannot save, and requests that change something time out | Two of three copies are gone, so no second copy can confirm a change. Bring one back: check the Pods, their nodes and their volumes. Saving works again on its own, and no confirmed change was lost. |
| The API log says the certificate of the database is signed by an unknown authority, for more than two minutes | The API reads the CA from the Secret `gameplane-db-ca`, and the kubelet updates the mounted file within about a minute of a change. If it stays wrong, check that the Secret exists and restart the API Pod. |

## Cannot sign in

| What you see | Cause and fix |
| --- | --- |
| Sign-in succeeds, then the login page comes back | The session cookie is `Secure`. Use HTTPS, or `localhost` on your own machine. |
| "Invalid credentials" for an account you know | The message is the same for a wrong password and an unknown user, on purpose. Reset the password with `bootstrap-admin --force` ([first-time setup](install.md#first-time-setup)). |
| Requests are refused after several attempts | Login is rate limited per address and per account. Wait a few minutes. Behind a proxy, check `api.trustedProxies`, or every user shares one address ([client IP extraction](security.md#client-ip-extraction-from-forwarded-headers)). |
| OIDC sign-in fails or local login was turned off | See [lockout guard and break-glass](security.md#lockout-guard-and-break-glass) and [OIDC provider setup](oidc.md). |
| Signed in, but a server or action is missing | The role is bound in another namespace or lacks the permission, the person has no access to that server, or a Block applies. See [authorization](security.md#authorization) and [per-server access](security.md#per-server-access). |

## Server stays Pending

Run `kubectl -n gameplane-games describe pod <server>-0` and read the events
at the bottom. The same events are on the server's **Events** tab.

| Event or condition | Cause and fix |
| --- | --- |
| `FailedScheduling`, insufficient cpu or memory | No node has room for the requests. Lower the server's resources, free capacity or add a node. See [sizing](sizing.md). |
| `FailedScheduling`, node selector or taint | A game worker policy is set and no labeled, tainted worker matches. See [management workers](production-placement.md#management-workers). |
| `PVCProvisioningFailed`, or the PVC stays Pending | The StorageClass does not exist or cannot provision. `kubectl -n gameplane-games get pvc` and check `operator.gameDataStorage.storageClassName`. |
| `exceeded quota` on the StatefulSet | The namespace quota is used up. See [tenant namespace quotas](production-placement.md#tenant-namespace-quotas). |
| No Pod at all, and the server's `SecurityAllowed` condition is False | The template is refused under Restricted pod security (Hostport exposure, a root override that is not allowed, or, with `podSecurity.enforceRestricted=true`, no numeric user). See [pod security](security.md#pod-security) and [server security overrides](security.md#server-security-overrides). |
| No Pod at all, `PortAllocation` condition is False | The port pool has no free port. See [port pools](networking.md#port-pools). |

## Server stays Starting

1. Read the game's own output on the **Logs** tab, or
   `kubectl -n gameplane-games logs <server>-0 --all-containers`.
2. The game is downloading files and the log shows timeouts: with
   NetworkPolicies on, game Pods may only reach public addresses on ports 80
   and 443 (`networkPolicies.gameEgress`). A download from another port or
   from a private address is blocked. With `gameEgress.enabled: false`, every
   download is blocked until you add a policy.
3. `ImagePullBackOff`: the image name is wrong, the registry needs a pull
   Secret, or the cluster cannot reach it.
4. The first start of a large game can take many minutes while it downloads
   its server files. Compare with the module's README before you assume a
   fault.
5. A modpack is installing: check the `ModpackReady` condition.

## Server fails or crashes

1. `kubectl -n gameplane-games describe pod <server>-0`. `OOMKilled` means the
   game reached its memory limit: raise it on the server's Resources tab.
2. A crash loop with permission errors on `/data` after enabling Restricted
   pod security or changing the run-as user: the files belong to another
   user. See [server security overrides](security.md#server-security-overrides).
3. A crash right after a mod or config change: undo it in the file manager,
   or restore the last backup ([restore one server](disaster-recovery.md#restore-one-server)).
4. Phase `Failed` with a message on the server's Overview: the message names
   the object the operator could not create.
   `kubectl -n gameplane-games get gameserver <server> -o jsonpath='{.status.conditions}'`.
5. To correct a setting, change it on the server. A server that has not become
   ready restarts with the new setting on its own; you do not need to delete
   the pod.

## Players cannot connect

1. Check the expose mode. The default is `ClusterIP`, which is reachable only
   inside the cluster. Use `NodePort`, `LoadBalancer`, or a
   [tunnel](tunnels.md).
2. Use the address and port from the server's Overview. A NodePort is a high
   port on the node, not the game's usual port. See
   [connecting to a NodePort server](networking.md#connecting-to-a-nodeport-server).
3. `LoadBalancer` with no address: read the `AddressAssignment` condition. See
   [troubleshooting address assignment](networking.md#troubleshooting-address-assignment).
4. Check the path outside the cluster: firewall, router port forward, and the
   protocol. Many games use UDP.
5. With a tunnel: see [relay health](relay-health.md).
6. A sleeping server that does not wake when a player connects: see
   [wake on connect](idle-sleep.md#wake-on-connect).

On Cilium, players who arrive through a gateway Pod in the cluster are refused
until `networkPolicies.gameIngress.peerSelectors` names it. See
[Cilium](networking.md#cilium).

`kubectl port-forward` skips NetworkPolicy, so a connection that works through
it does not prove that players can connect.

## Console, files or status missing

The dashboard reaches a server through its agent sidecar.

1. `kubectl -n gameplane-games get pod <server>-0`. Both containers must be
   ready. Read the agent's log with `-c agent`.
2. The status is stale or the server looks offline while the game runs: the
   agent reports its heartbeat to the Kubernetes API server. If the API server
   has a public address and the chart was rendered offline (`helm template`,
   Argo CD), set `networkPolicies.apiServerCIDRs`. On Cilium, check
   [the API server policies](networking.md#api-server).
3. The console connects and shows nothing: the game has no RCON or console
   protocol configured, or its RCON password changed. See the module's README.
4. On a registered remote cluster, files and console need the gateway. See
   [remote request routing](multicluster-agent-gateway.md).
5. Disk usage is the same on every server: an old agent image is pinned. See
   [upgrading agents](install.md#upgrading-agents-for-per-server-disk-usage).

## Gameplane's own parts cannot reach each other

Every part has a certificate that the Pod `gameplane-pki` issues and renews. Start
with what that Pod knows:

```sh
kubectl -n gameplane-system get configmap gameplane-pki-status -o jsonpath='{.data}'
```

`problem` names what is wrong, and is empty when all certificates of Gameplane's
own parts are current. The operator issues those of game servers and names the
servers that are behind in another ConfigMap:

```sh
kubectl -n gameplane-system get configmap gameplane-pki-servers -o jsonpath='{.data}'
```

| What you see | Cause and fix |
| --- | --- |
| A new Pod stays in `ContainerCreating` with the event `secret "gameplane-pki-..." not found` | Normal for the first seconds of an install. If it stays, the issuer does not run or may not write Secrets: check the Pod `gameplane-pki` and its log. |
| `caller refused` in the log of a part, or the alert on refused callers | The `reason` says why: `no_certificate` (something without a certificate knocks, often a Prometheus with old settings), `unknown_authority` (a certificate of another install or of a CA that was replaced), `expired`, or `role_not_allowed` (the certificate belongs to a part that has no business there). See [the alert](monitoring.md#gameplanecallersrefused). |
| 502 or `tls` errors from the Ingress controller after an upgrade | The dashboard speaks HTTPS. See [HTTPS between the Ingress controller and the dashboard](networking.md#https-between-the-ingress-controller-and-the-dashboard). |
| `gameplane-pki-legacy` still lists a server | Its agent image is from before the single CA, often because the image is pinned (`operator.agentImage`, or `spec.agent.image` in the GameTemplate). Move the pin to this release; the server keeps working until then. |
| SFTP, the syslog bridge or DNS stopped after an upgrade of the main chart | Upgrade that add-on to the same version. |
| Everything fails with `certificate has expired or is not yet valid` | Look at the ends in `gameplane-pki-status` and at `problem` there. If the CA itself has ended, [replace it](certificates.md#replace-the-ca), or [your own one](certificates.md#replace-a-ca-of-your-own) with `pki.caSecretRef.name`. If all are still valid, the clock of a node is wrong: a certificate is valid from one hour before it is issued, so a clock that is further behind refuses it. |

To replace a certificate or the CA, see [certificates.md](certificates.md).

## Backup or restore fails

Open the backup in the dashboard, or
`kubectl -n gameplane-games get backup <name> -o jsonpath='{.status.message}'`.

| Message or symptom | Cause and fix |
| --- | --- |
| Repository Secret not found, or missing key | The Secret named in `repoRef` needs the keys `repo` and `password`, in the server's namespace. An `sftp:` repository also needs `ssh-privatekey` and `known_hosts`. |
| `Access Denied`, `no credentials` or `AuthorizationFailure` from S3, B2 or Azure | The destination has no provider credentials, or the wrong ones. Save it again in the dashboard with the access key (S3), application key (B2) or account key (Azure); they are stored as `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, `B2_ACCOUNT_ID`/`B2_ACCOUNT_KEY` or `AZURE_ACCOUNT_NAME`/`AZURE_ACCOUNT_KEY`. |
| `gameplane ssh: ... knownhosts: key mismatch` or `has no entry` | The SFTP server's host key is not the one in the destination's known hosts. Check the server's fingerprint, then save the destination again with the right `known_hosts` line. |
| The Job runs and times out connecting | Backup Pods may only reach the ports in `networkPolicies.backupEgress` (443 and 22 by default). Add your repository's port. If the repository runs in the cluster and you use Cilium, also set `peerSelectors`. See [Cilium](networking.md#cilium). |
| `permission denied` on a file | The backup worker cannot read a file that only the game's user may read. Check the ownership of the server's files. |
| Job Pod Pending | No capacity or no quota for the worker. See [backup resources](production-placement.md#overrides-and-upgrades). |
| Backup succeeded but `Consistency` is False | The copy was taken while the game wrote to several volumes. See [backup consistency](operator-operations.md#backup-consistency-and-volume-coverage). |
| Restore failed and the server stays stopped | The data may be partly replaced. The message names the recovery point Gameplane took before the restore (`status.preRestoreSnapshot`): restore that snapshot, or check the data and run the restore again, before you start the server. If the recovery point itself failed, nothing was changed. |
| Restore failed at the recovery point | Gameplane could not write the safety snapshot to the repository. Check that the repository credentials allow writing and that the repository is reachable, or set `backups.preRestoreRecoveryPoint.enabled` to `false` to restore without one. Nothing was changed. |
| Upload refused | The file is larger than `backups.maxUploadSize`, there is no StorageClass for the staging volume, or the archive failed a safety check. The message names which. |

Who may run which operation at the same time is described in
[shared operation ownership](operator-operations.md#shared-operation-ownership).

## Module catalog problems

1. `kubectl -n gameplane-system get modulesources` and read the `Synced` and
   `Ready` conditions of the source.
2. A source with signature verification on refuses every bundle without a
   valid signature. Check the public key in `spec.verify`.
3. The operator refuses link-local and metadata addresses for git and HTTP
   sources. See [module supply chain](security.md#module-supply-chain).
4. A Module that is `Failed` with `DigestMismatch` or `VersionUnavailable`
   points at content that changed or was removed. See
   [module authoring](module-authoring.md).

## Upgrade fails

| What you see | Cause and fix |
| --- | --- |
| A message about the per-server access reset, a fenced API, or `api.accessMaintenance` | The first upgrade from 0.6.x, and offline renders, need extra steps. Follow [Upgrade to per-server access](upgrades/per-server-access.md). |
| A nil or missing value error | `--reuse-values` skips defaults of new keys. Run again with `--reset-then-reuse-values`, or pass your values file with `-f`. See [upgrading](install.md#upgrading). |
| A message that starts with "First upgrade at api.replicas=1" or "Wait for the HA-capable PostgreSQL singleton rollout" | PostgreSQL high availability is enabled in two steps. See [API rollout and PostgreSQL availability](install.md#api-rollout-and-postgresql-availability). |
| "api requires api.replicas=1 unless native PostgreSQL HA is enabled" | More than one API replica needs `api.postgresHA.enabled`. |
| The CRD apply hook Job fails | The cluster cannot pull `crds.autoApply.image`, or the hook cannot be scheduled. See [Helm CRD caveat](install.md#helm-crd-caveat). |
| Game Pods restart after the upgrade | Expected, once per server, when the agent image changed: each release brings a new one, and the agent runs in every game Pod. If you pin the agent image (`operator.agentImage`, or `spec.agent.image` in the GameTemplate) and did not change it, or if a server keeps restarting, look for another cause: see [server fails or crashes](#server-fails-or-crashes). |

## Asking for help

Open an issue with the Gameplane version, the Kubernetes distribution and
version, what you expected, what happened, and the evidence from the top of
this page. Remove passwords, tokens, kubeconfigs, addresses you do not want
public, and player names first. Report a suspected security problem privately
instead: see [`SECURITY.md`](../SECURITY.md).
