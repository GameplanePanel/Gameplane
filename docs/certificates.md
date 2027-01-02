# Certificates between Gameplane's parts

Gameplane's parts talk to each other over mTLS. The Pod `gameplane-pki` creates
one certificate authority (CA) for the install and one certificate per part. It
renews each certificate 30 days before its end, and the parts take the new one
without a restart. What each certificate allows is in
[security.md](security.md#api--agent).

This page is for the cases where you want to act yourself. Every command assumes
that Gameplane is installed in the namespace `gameplane-system`. None of them
restarts a game server or a part of the panel.

| Object | Kind | Holds |
|---|---|---|
| `gameplane-ca` | Secret | the CA with its key |
| `gameplane-pki-<part>` | Secret | the certificate of one part |
| `<server>-agent-tls`, `<server>-capture-tls`, `<server>-tunnel-tls` | Secret, in the server's namespace | the certificates of one game server's parts |
| `gameplane-ca-bundle` | ConfigMap | the public CA certificate |
| `gameplane-pki-status` | ConfigMap | the end of every certificate, problems, and the step of a CA replacement |
| `gameplane-pki-servers` | ConfigMap | the game servers whose certificates are behind |

## See the state

```sh
kubectl -n gameplane-system get configmap gameplane-pki-status -o jsonpath='{.data}'
```

`problem` is empty when every certificate is current. `settled` is `true` once
all parts, game servers included, have used the present CA for five minutes.

## Replace the certificate of one part

Delete its Secret. The issuer writes a new one with a new key within 15 seconds,
and the part uses it a minute or two later. This example does it for the API:

```sh
kubectl -n gameplane-system delete secret gameplane-pki-api
```

The operator does the same for a game server:

```sh
kubectl -n <namespace> delete secret <server>-agent-tls
```

Do this only while the server's configuration is valid. The operator refuses a
server with an invalid one before it writes a missing certificate, and a Pod
that starts without the Secret waits until you have fixed the configuration.

The old certificate stays valid until its own end, at most 90 days away. If its
key was stolen, replace the CA: that is what makes every older certificate
worthless.

## Replace the CA

Do this when somebody may have read `gameplane-ca` or the key of one part. Start
it with one command:

```sh
kubectl -n gameplane-system annotate secret gameplane-ca gameplane.local/replace-ca=start --overwrite
```

The issuer does the rest and takes about 12 minutes:

| `replacementStep` | What happens |
|---|---|
| `trust-both` | Every part also trusts the new CA. The old one still signs |
| `reissue` | Every part gets a certificate of the new CA. The old one is still trusted |
| `finish` | Every part gets to trust the new CA alone |
| empty again | The old CA is gone, and so is every certificate it signed |

After each step the issuer waits until every certificate has followed, and after
the first two also five minutes for the files to reach the Pods. Wait for the start, then the end:

```sh
kubectl -n gameplane-system wait --for=jsonpath='{.data.phase}'=rotating configmap/gameplane-pki-status --timeout=2m
kubectl -n gameplane-system wait --for=jsonpath='{.data.phase}'=current configmap/gameplane-pki-status --timeout=20m
```

Then look at `installCAFingerprint` in `gameplane-pki-status`: it is a new one.

- **It can stop anywhere.** The state is in `gameplane-ca` itself. When the
  issuer restarts it waits five more minutes and goes on.
- **It does not go on.** `gameplane-pki-servers` lists the servers that are
  behind under `behind`, and `problem` in `gameplane-pki-status` says what else
  is wrong. Nothing breaks while it waits: both CAs are trusted. It also waits
  while `gameplane-pki-servers` is missing, which the operator writes: look at
  whether the operator runs.
- **The CA has already ended.** Then no part accepts another, and `problem` says
  so. The same command repairs it: the issuer leaves out the first step, and the
  parts work again when their new files arrive, within about two minutes. The
  rest of the replacement follows as usual.
- **Archive downloads and uploads.** A running backup export or restore upload
  keeps its certificate for as long as it runs. A connection that opens to it
  after the second step fails. Start the export or upload again, or replace the
  CA when none is running.
- **Your own copies of the CA.** An Ingress controller, a reverse proxy or a
  Prometheus in another namespace that has a copy needs the new one before
  `reissue` starts. Copy `gameplane-ca-bundle` during `trust-both`: it then holds
  both CAs. Copy it once more after the end, so that the old CA goes there too.
- **Your own copies of the monitoring certificate.** Copy the new one during
  `reissue`. The old one stops working with `finish`.
- **Remote clusters.** Every cluster has a CA of its own. Repeat the command on
  each one you want to change. The link between the panel and a gateway does not
  use this CA.

## Replace a CA of your own

With `pki.caSecretRef.name` the CA is yours, and Gameplane never writes that
Secret. Take the same three steps in it. `ca.crt` may hold several certificates:
all of them are trusted, and the one that belongs to `ca.key` signs.

1. Append the certificate of the new CA to `ca.crt`. Leave `ca.key` as it is.
2. Put the key of the new CA into `ca.key`. Leave both certificates in `ca.crt`.
3. Remove the certificate of the old CA from `ca.crt`.

After each step, wait for two things before you take the next one. First, that
the issuer has read your change:

- After step 1 `gameplane-ca-bundle` holds one certificate more than before, and
  after step 3 one fewer.
- After step 2 the fingerprint is another one.

```sh
kubectl -n gameplane-system get configmap gameplane-ca-bundle -o jsonpath='{.data.ca\.crt}' | grep -c BEGIN
kubectl -n gameplane-system get configmap gameplane-pki-status -o jsonpath='{.data.installCAFingerprint}{"\n"}'
```

If nothing changes within a minute, look at your Secret in the cluster. Second,
that every part follows. This command ends when they do:

```sh
kubectl -n gameplane-system wait --for=jsonpath='{.data.settled}'=true configmap/gameplane-pki-status --timeout=20m
```

With Argo CD or Flux each step is one commit to wherever your Secret comes from.
Changing `pki.caSecretRef.name` to another Secret works too, but it skips the
steps: calls between parts fail for up to two minutes, until every Pod has its
new files. When your CA has already ended, there is nothing left to keep working:
put the new certificate and key in at once.

## Docker Compose panel

The panel keeps its CA in the volume `panel-pki`. To replace it, remove the
volume and start the panel again. The panel is away for a few seconds; the game
servers it manages run in other clusters and do not notice. Run this where you
started the panel, in the root of the repository:

```sh
docker compose -f deploy/standalone/compose.yaml down
docker volume rm gameplane-panel_panel-pki
docker compose -f deploy/standalone/compose.yaml up -d
```

A reverse proxy in front of the panel needs the new CA certificate, see
[standalone-panel.md](standalone-panel.md).

## A lost CA

When `gameplane-ca` is deleted, the running issuer puts it back from memory. When
both the Secret and the issuer Pod are gone, for example in a restored cluster,
the issuer makes a new CA and every certificate again. Calls between parts fail
until every Pod has its new files, about two minutes. No data depends on this CA.
