#!/usr/bin/env bash
# Bootstrap a local kind cluster for Gameplane development.
#
# Usage: deploy/kind/up.sh [cluster-name]
#
# Idempotent — if the cluster already exists the script exits 0 without
# modifying it. Invoked by `make dev-up`.

set -euo pipefail

CLUSTER="${1:-gameplane-dev}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CONFIG="${HERE}/cluster.yaml"

# Local OCI registry settings — published on the host as
# localhost:${REG_HOST_PORT} for `oras push`, and reachable from cluster
# pods as ${REG_NAME}:${REG_INTERNAL_PORT} after the kind-network attach.
REG_NAME="kind-registry"
REG_HOST_PORT="${GAMEPLANE_REG_HOST_PORT:-5001}"
REG_INTERNAL_PORT=5000

# F-232: a re-run of this script (cluster already exists) must not silently
# act on whatever context `kubectl`/`helm` currently have selected — it has
# to stay pinned to this cluster's own context, kind-${CLUSTER}, on every
# call. `kind create cluster` sets the current-context as a side effect on
# first create, which is exactly the behavior that hides this bug: it only
# shows up on a second run against an already-existing cluster, once some
# other context has since become current. Shadow `kubectl` for the rest of
# this script instead of threading --context through every call site.
KCTX="kind-${CLUSTER}"
kubectl() { command kubectl --context "${KCTX}" "$@"; }

# ingress-nginx manifest pin: a controller release tag, never a branch. Same
# rule as MetalLB (metallb.sh) — bumping it is a deliberate edit.
INGRESS_NGINX_VERSION="controller-v1.15.1"

# kind ships no LoadBalancer implementation, so without MetalLB every
# LoadBalancer Service sits at <pending> forever and a GameServer's
# spec.networking.addressPool preference has nothing to act on.
# shellcheck source=deploy/kind/metallb.sh
. "${HERE}/metallb.sh"

# Two address pools to develop the pool override against. Their ranges MUST be
# carved from the kind docker bridge subnet: an address outside it is
# unroutable from the nodes, so MetalLB would hand out addresses nothing can
# reach and a "working" pool assignment would point at a dead endpoint. The
# prefix is read back from docker rather than hardcoded, because the bridge
# subnet is docker's choice (commonly 172.18.0.0/16) and not guaranteed.
apply_metallb_pools() {
    local subnet prefix range_east range_west attempt
    subnet="$(docker network inspect kind \
        -f '{{range .IPAM.Config}}{{.Subnet}} {{end}}' | tr ' ' '\n' | grep -m1 '\.' || true)"
    case "${subnet}" in
    */16) ;;
    *)
        echo "unexpected kind bridge subnet '${subnet}' (want an IPv4 /16) — cannot carve address pools" >&2
        return 1
        ;;
    esac
    prefix="$(echo "${subnet}" | cut -d. -f1,2)"
    range_east="${prefix}.255.100-${prefix}.255.110"
    range_west="${prefix}.255.200-${prefix}.255.210"

    echo "defining MetalLB pools pool-us-east (${range_east}) and pool-us-west (${range_west})"
    # IPAddressPool and L2Advertisement are gated by MetalLB's validating
    # webhook, which keeps refusing connections for a few seconds after the
    # controller Deployment reports Available. Retry instead of racing it.
    for attempt in 1 2 3 4 5 6 7 8 9 10; do
        if kubectl apply -f - <<EOF
apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata:
  name: pool-us-east
  namespace: metallb-system
spec:
  addresses:
    - ${range_east}
---
# pool-us-west never auto-assigns: only a Service that explicitly names it
# draws from it, so "the address came from pool-us-west" is proof the
# operator's pool translation ran, not an accident of allocation order.
apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata:
  name: pool-us-west
  namespace: metallb-system
spec:
  autoAssign: false
  addresses:
    - ${range_west}
---
apiVersion: metallb.io/v1beta1
kind: L2Advertisement
metadata:
  name: pool-us-east
  namespace: metallb-system
spec:
  ipAddressPools:
    - pool-us-east
---
apiVersion: metallb.io/v1beta1
kind: L2Advertisement
metadata:
  name: pool-us-west
  namespace: metallb-system
spec:
  ipAddressPools:
    - pool-us-west
EOF
        then
            return 0
        fi
        echo "  pool apply failed (attempt ${attempt}/10) — waiting for the MetalLB webhook"
        sleep 5
    done
    echo "MetalLB pools never applied — webhook did not come up" >&2
    return 1
}

# The chart defaults operator.addressManager to "none", which records a pool
# preference as unhonored instead of translating it. This cluster runs MetalLB
# (above), so the operator must be told so — but not from here: `make dev-up`
# runs `make dev-install` after this script, and that is a
# `helm upgrade --install` *without* --reuse-values, so any value set by a
# helm upgrade here is discarded moments later. The flavor is passed on that
# install instead, from the Makefile's ADDRESS_MANAGER (kind default:
# metallb).

# Bring up a registry container if there isn't one. Same recipe as
# https://kind.sigs.k8s.io/docs/user/local-registry/ — keeps the data
# inside Docker so it survives kind cluster recreates.
#
# F-234: a container that exists but is stopped (e.g. after a host reboot,
# or `docker stop kind-registry` by hand) is neither "running" nor absent.
# `docker inspect` on it still succeeds, so the naive running-check above
# would try `docker run --name kind-registry` again, which fails on the
# name conflict and — under `set -e` — aborts the whole bootstrap. Restart
# the existing container in that case instead of trying to create a new one.
#
# Pulled into its own function (rather than inline) so
# hack/test-up-registry.sh can source this file and exercise all three
# states (absent / stopped / running) against a stubbed `docker`.
ensure_registry() {
    local state
    state="$(docker inspect -f '{{.State.Running}}' "${REG_NAME}" 2>/dev/null || true)"
    if [ "${state}" = "true" ]; then
        : # already running
    elif [ -n "${state}" ]; then
        echo "restarting stopped local registry ${REG_NAME}"
        docker start "${REG_NAME}" >/dev/null
    else
        echo "starting local registry ${REG_NAME} on localhost:${REG_HOST_PORT}"
        docker run -d --restart=always \
            -p "127.0.0.1:${REG_HOST_PORT}:${REG_INTERNAL_PORT}" \
            --name "${REG_NAME}" registry:2 >/dev/null
    fi
}

# Allow hack/test-up-registry.sh to `source` this script (to reach
# ensure_registry and the kubectl() wrapper above) without running the rest
# of the bootstrap or requiring kind/kubectl/helm/docker to be installed.
if [ -n "${GAMEPLANE_UP_SH_SOURCE_ONLY:-}" ]; then
    return 0 2>/dev/null || exit 0
fi

# `type -P` (unlike `command -v`) only matches an actual executable on PATH
# and ignores shell functions — required here because kubectl() above is a
# shell function of the same name, and `command -v kubectl` would report it
# as found even with no real kubectl binary installed, silently defeating
# this check.
need() { type -P "$1" >/dev/null 2>&1 || { echo "missing: $1" >&2; exit 1; }; }
need kind
need kubectl
need helm
need docker

ensure_registry

if kind get clusters | grep -qx "${CLUSTER}"; then
    echo "cluster ${CLUSTER} already exists — skipping create"
else
    echo "creating kind cluster ${CLUSTER}"
    kind create cluster --name "${CLUSTER}" --config "${CONFIG}"
fi

# Attach the registry to kind's network so pods can pull from
# kind-registry:5000.
if ! docker network inspect kind | grep -q "\"${REG_NAME}\""; then
    docker network connect kind "${REG_NAME}" || true
fi

# Tell each node's containerd that <REG_NAME>:<port> is a known
# registry, mirroring the upstream local-registry recipe. This makes
# `kubectl run --image=kind-registry:5000/...` work out of the box.
for node in $(kind get nodes --name "${CLUSTER}"); do
    docker exec "${node}" mkdir -p "/etc/containerd/certs.d/${REG_NAME}:${REG_INTERNAL_PORT}"
    cat <<EOF | docker exec -i "${node}" tee "/etc/containerd/certs.d/${REG_NAME}:${REG_INTERNAL_PORT}/hosts.toml" >/dev/null
[host."http://${REG_NAME}:${REG_INTERNAL_PORT}"]
EOF
done

# Document the registry inside the cluster (matches the upstream KEP).
kubectl apply -f - <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: local-registry-hosting
  namespace: kube-public
data:
  localRegistryHosting.v1: |
    host: "localhost:${REG_HOST_PORT}"
    help: "https://kind.sigs.k8s.io/docs/user/local-registry/"
EOF

kubectl cluster-info --context "kind-${CLUSTER}" >/dev/null

# ingress-nginx — the Gameplane dashboard is reached through the ingress
# mapped to host ports 8080/8443 by cluster.yaml.
if ! kubectl get ns ingress-nginx >/dev/null 2>&1; then
    echo "installing ingress-nginx ${INGRESS_NGINX_VERSION}"
    apply_remote_manifest \
        "https://raw.githubusercontent.com/kubernetes/ingress-nginx/${INGRESS_NGINX_VERSION}/deploy/static/provider/kind/deploy.yaml"
    kubectl wait --namespace ingress-nginx \
        --for=condition=Ready pod \
        --selector=app.kubernetes.io/component=controller \
        --timeout=180s
fi

install_metallb
apply_metallb_pools

# CloudNativePG runs the panel's PostgreSQL database, the default of a new
# install (spec 055). `make dev-install` asks for one copy of it.
KUBE_CONTEXT="${KCTX}" "${HERE}/cnpg.sh" install

# Control-plane namespace. The games namespace (Values.gamesNamespace)
# is created and owned by the Helm chart's templates/namespaces.yaml —
# pre-creating it here makes `helm install` fail, because Helm refuses to
# adopt a namespace that lacks its ownership label/annotations.
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: Namespace
metadata:
  name: gameplane-system
EOF

echo
echo "✓ cluster ${CLUSTER} ready"
echo "  kubectl config use-context kind-${CLUSTER}"
echo "  MetalLB ${METALLB_VERSION} with pools pool-us-east (auto-assign) and pool-us-west (explicit only)"
echo "  CloudNativePG $("${HERE}/cnpg.sh" version) for the panel database"
