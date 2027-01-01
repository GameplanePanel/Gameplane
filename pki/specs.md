# pki — Specification

**Status:** pre-v1 (v0.6.5)  
**Module / package:** `github.com/GameplanePanel/gameplane/pki`  
**Dependencies:** stdlib only (Go 1.27+) in the root package and `issuer/`; `kubestore/` uses client-go

## Purpose

Certificates of the connections between Gameplane's own parts (spec 057): who a part is, how it gets its certificate, and how the other side checks it. Used by:
- **API binary** (`api/cmd/pki.go`): `pki serve` runs the issuer for the release namespace, in the Pod `gameplane-pki` of every install; `pki files` writes the certificates of the Docker Compose panel into a folder.
- **Operator** (`operator/internal/controller/partcerts.go`): reads the status for its metrics. It does not run the issuer: creating Secrets cannot be limited to names, and an account that creates and reads them can get a token of any ServiceAccount beside it.

No connection uses these certificates yet. The parts move to them in the next steps of spec 057.

## Responsibilities

1. Identities (`identity.go`): one URI per certificate, `spiffe://gameplane.internal/ns/<namespace>/part/<role>`, with `/server/<server>` before `/part` for the parts of one game server. `ParseIdentity` accepts exactly the text `URI` writes.
2. Issue (`issue.go`): a CA (ECDSA P-256, 10 years, or a supplied RSA or ECDSA one), leaf certificates with an own key each, and `Current`, which says whether a certificate still fits its request, a shortened lifetime included, and why not. A certificate never ends after its CA.
3. Load (`source.go`): a `Source` is asked again for every new connection. `DirSource` reads a mounted Secret from one `..data` generation, and reads again when that generation was removed meanwhile. Broken material refuses connections; nothing falls back to older trust.
4. Check callers (`tls.go`): `Server` lets in the listed roles only and refuses the rest in the handshake, before a request exists; `Client` checks that it reached the role, and for per-server roles the server, it meant.
5. Serve (`listen.go`): `ListenAndServeTLS` ends connections without a reset, which would make `kubectl port-forward` drop every connection it carries. Used by the API and the telemetry receiver, the Go parts people forward a port to; the web server does the same with `lingering_close`.
6. Keep certificates current (`issuer/`): a pass every 15 seconds compares each listed part with its Secret and creates, renews, repairs or removes it.

## Non-goals / boundaries

- No setting turns a check off, and there is no `InsecureSkipVerify`.
- The certificates of game servers are issued by the operator's GameServer controller, not by the loop.
- The issuer never writes a supplied CA, never replaces a CA it cannot read, and never touches a Secret without its `gameplane.local/managed-by: pki` annotation.
- Logging and counting refused callers is the receiver's job, through `Server.OnRefused`.

## Directory & package layout

```
pki/
├── identity.go     # Role, Identity, URI form
├── issue.go        # CA, Request, Issue, Current
├── source.go       # Material, Source, DirSource, Check
├── tls.go          # Server, Client, Refusal, BrowserTLSConfig
├── listen.go       # ListenAndServeTLS
├── issuer/         # Issuer loop, status, part lists, Store interface, FileStore
└── kubestore/      # Store on the Kubernetes API
```

## External interface / contracts

- Names, Secret layout and lifetimes: `specs/057-encrypt-internal-connections/contracts/identities.md`.
- Part lists: ConfigMaps labelled `gameplane.local/pki-parts: "true"`, key `parts.json`. The Secret name follows from the role (`gameplane-pki-<role>[-<provider>]`), so a list cannot point the issuer elsewhere. No list, or one that does not parse, removes nothing. The same entry may be in several lists; two entries for one Secret that differ, or one list that names it twice, are a problem, and the first one counts.
- `Server.TLSConfig` makes the configuration of a port that checks its callers. `Server.Configure` does the same to a configuration a library made for its own listener (controller-runtime's metrics server) and needs no certificate yet: until there is one, every handshake fails.
- `gameplane-ca` holds the CA and its key; `gameplane-ca-bundle` its public part; `gameplane-pki-status` the last result (`installCAFingerprint`, `installCANotAfter`, `certificates` with role and end of each, `problem`, `observedAt`), written on a change and once an hour.
- The status also has `phase` (`current`, `rotating`, or `unknown` while the CA could not be read since the issuer started and no earlier status exists), `replacementStep` and `settled`. A replacement of the generated CA is started by the annotation `gameplane.local/replace-ca: start` on `gameplane-ca`, which then holds the step (`trust-both`, `reissue`, `finish`); `next.crt` and `next.key` in the Secret are the CA that signs next. `pki/issuer/replace.go` goes on when every certificate has followed for five minutes.
- `gameplane-pki-servers` is written by the operator: `generation` (the `pki.CA` generation every game server follows, empty while one is behind), `behind` and `behindTotal`. Without this ConfigMap a replacement waits, unless the part lists name no operator.
- `gameplane-pki-legacy` is written by the operator, not by the issuer: the state of an upgrade as `phase` (`install-only`, `transition`, `unknown` when it could not be read), `legacyAuthorities`, `legacyDependents` (`namespace/server/role`, one per line, at most 200) and `legacyDependentsTotal`.
- A new role or DNS provider needs its Secret name in the Role `gameplane-pki` (`charts/gameplane/templates/pki.yaml`); `charts/tests/check_pki.py` compares the two.
- `FileStore` writes each Secret as a folder with kubelet-style generations and gives it to the container user that reads it, which needs a process running as root.

## Testing

Unit tests beside the code, a fuzz test for the URI parser, `operator/internal/controller/partcerts_envtest_test.go` against a real API server, and `charts/tests/check_pki.py`; coverage gate 90 (`.testcoverage.yml`). CI only (repository rule 8).
