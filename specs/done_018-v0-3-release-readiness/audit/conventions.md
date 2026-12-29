# Conventions (shared by every procedures file)

## Cluster

Export the test cluster kubeconfig:
```sh
export KUBECONFIG=~/test-cluster.yaml
```

The Gameplane release is in namespace `gameplane-system`, named `gameplane`. Game servers are in namespace `gameplane-games`.

## Reaching the API

Per OD-016, the ingress host `gameplane.local` is not used: it does not resolve from the audit devbox. Run:
```sh
kubectl port-forward -n gameplane-system svc/gameplane-web 18080:80
```

Use `GP=http://127.0.0.1:18080` for all API requests. The ingress sends `/` to `gameplane-web`, which serves the dashboard and proxies API paths to `gameplane-api`.

## Sessions

Create a session with a POST to `$GP/auth/login`:
```sh
curl -s -D headers.txt -H "Content-Type: application/json" \
  -d '{"username":"audit018-admin","password":"<password>"}' \
  $GP/auth/login
```

The response sets `gameplane_session` and `gameplane_csrf` cookies (both `HttpOnly` and `Secure`). Capture them:
```sh
grep -i "^set-cookie:" headers.txt | grep gameplane_session > ~/gameplane-audit-018/session-<role>.txt
grep -i "^set-cookie:" headers.txt | grep gameplane_csrf >> ~/gameplane-audit-018/session-<role>.txt
chmod 600 ~/gameplane-audit-018/session-<role>.txt
rm headers.txt
```

Over plain HTTP, `curl` drops `Secure` cookies. Instead, extract and send them back:
```sh
SESS=$(grep gameplane_session ~/gameplane-audit-018/session-<role>.txt | cut -d'=' -f2 | cut -d';' -f1)
CSRF=$(grep gameplane_csrf ~/gameplane-audit-018/session-<role>.txt | cut -d'=' -f2 | cut -d';' -f1)
curl -H "Cookie: gameplane_session=$SESS; gameplane_csrf=$CSRF" \
  -H "X-Gameplane-CSRF: $CSRF" \
  $GP/api/path
```

Every mutating request also includes `-H "X-Gameplane-CSRF: <gameplane_csrf value>"`.

## Accounts

One session per role per round:
- `audit018-admin`: full access
- `audit018-operator`: operator access
- `audit018-viewer`: read-only access
- `audit018-collab`: collaborator access (when needed)

Admin access follows OD-015: `audit018-admin` is created with `kubectl exec -n gameplane-system deploy/gameplane-api -- /api bootstrap-admin --username audit018-admin` (the image's entrypoint is `/api`, see `api/Dockerfile`), and its password is kept in `~/gameplane-audit-018/admin.env` (mode 600, off-git). The other role accounts are created through the API as that admin.

## Login budget

Rate limits per cluster:
- IP burst 10 (5/min)
- User burst 6 (3/min)

Each procedure states its login cost. Procedures that spend the budget on purpose (brute force, throttling tests) are marked **deferred to T031** and run last.

## Naming and isolation

Every created object is named `audit018-<purpose>[-n]`, within Kubernetes' 63-character label limit.

Objects created with `kubectl` also carry the label `gameplane.io/audit: "018"`. Put it in the manifest's `metadata.labels`, or add it right after creating the object (`-l` on `kubectl apply` is a selector filter: it adds no label):
```sh
kubectl apply -f <file> -n gameplane-games
kubectl label -f <file> -n gameplane-games gameplane.io/audit=018
```

Pre-existing objects are **never** written to. This covers:
- GameServers: `mc-fabric`, `soak-bogus-pool`, `soak-no-preference`, `soak-pool-west`, `squad`
- ModuleSources: `default`, `uploads`

A procedure that needs an existing object creates its own `audit018-` copy first.

## Evidence

Save all evidence under `audit/evidence/<INV-ID>/`, redacted:
- Share tokens as `<token>` (not the actual token)
- No cookies, CSRF values, passwords or secrets
- Each file stays under 1 MB

Evidence of a security boundary or control that does not hold is a security finding. It goes to `audit/held/evidence/<ID>/` (git-ignored) instead, until the fix merges (OD-019).

## Automatable?

Each procedure states `yes` or `no`. For `yes`, propose a bucket from `test/e2e/buckets.sh`:
- `operator`, `api-auth`, `api-roles`, `api-rbac`, `api-agent`, `api-mods`, `ratelimit`, `bot-fast`, `bot-heavy`, `multicluster`, `upgrade`
