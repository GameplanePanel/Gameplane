#!/usr/bin/env bash
# Check the local development loop that docs/contributing.md describes: create
# the cluster and its registry, build and load the images, serve the dashboard
# against the API, and remove it all.
#
# Usage: deploy/kind/dev-loop-check.sh
#
# It uses the names of `make dev-up`, so it refuses to run while that cluster
# exists. Needs docker, kind, kubectl, helm, oras and npm, and ports 5173 and 8000.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

cluster=gameplane-dev
context="kind-${cluster}"
if grep -qx "${cluster}" <<<"$(kind get clusters 2>/dev/null)"; then
    echo "kind cluster ${cluster} already exists; run make dev-down first" >&2
    exit 1
fi
kubectl() { command kubectl --context "${context}" "$@"; }
log="$(mktemp -d)"
forward="" vite=""
stop() {
    # npm starts vite as a child, so the whole process group has to go.
    [ -z "${vite}" ] || kill -- "-${vite}" 2>/dev/null || true
    [ -z "${forward}" ] || kill "${forward}" 2>/dev/null || true
    rm -rf "${log}"
}
trap stop EXIT

make dev-up
for name in operator api web; do
    kubectl -n gameplane-system rollout status "deployment/gameplane-${name}" --timeout=5m
done
echo "the local registry serves the modules"
kubectl wait modulesource/default --for=condition=Ready --timeout=5m
[ "$(kubectl get modulesource default -o json | jq '.status.modules | length')" -gt 0 ]

echo "make web-dev serves the dashboard and reaches the API"
kubectl -n gameplane-system port-forward svc/gameplane-api 8000:80 >"${log}/forward" 2>&1 &
forward=$!
(cd web && npm ci --no-audit --no-fund)
setsid make web-dev >"${log}/vite" 2>&1 &
vite=$!
answer() { curl -s --max-time 10 -o "${log}/body" -w '%{http_code}' "$@" || true; }
for _ in $(seq 60); do
    [ "$(answer -H 'Accept: text/html' http://localhost:5173/)" != 200 ] || break
    sleep 2
done
grep -q '<div id="root"' "${log}/body" || { cat "${log}/vite" >&2; exit 1; }
code="$(answer http://localhost:5173/healthz)"
[ "${code}" = 200 ] || { echo "/healthz through web-dev answered ${code}" >&2; cat "${log}/vite" "${log}/forward" >&2; exit 1; }

make dev-down
if grep -qx "${cluster}" <<<"$(kind get clusters 2>/dev/null)"; then
    echo "make dev-down left the cluster" >&2
    exit 1
fi
echo "the development loop works"
