#!/usr/bin/env bash
# Run the Gameplane scalability benchmark on a disposable cluster: a kind
# cluster this script creates, or an existing one named by REMOTE_KUBECONFIG
# and REMOTE_CONTEXT (deploy/kind/target.sh).
#
#   run.sh up                 create the kind cluster, build and install Gameplane and KWOK
#   run.sh run [flags...]     run scale-bench (flags are passed to the tool; --soak 24h
#                             runs the stability test instead of the size steps)
#   run.sh down               delete the kind cluster, or remove everything from the named one
#
# Environment:
#   SCALE_BENCH_CLUSTER       kind cluster name (default gameplane-scale)
#   SCALE_BENCH_TAG           image tag to build and install (default scale-bench)
#   SCALE_BENCH_SKIP_BUILD=1  install images that already exist locally
#   SCALE_BENCH_VALUES        extra Helm values file, for example larger resources
#   SCALE_BENCH_KIND_CONFIG   kind config file, for example to restrict oom_score_adj
#                             in an environment without CAP_SYS_RESOURCE
#   SCALE_BENCH_API_URL       https://host:port of the API on a named cluster (default: port 30080
#                             of a node's internal address, which this machine must reach)
#   SCALE_BENCH_OUT           result directory (default tmp/scale-bench in the repository)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "${HERE}/../../../.." && pwd)"
CLUSTER="${SCALE_BENCH_CLUSTER:-gameplane-scale}"
TAG="${SCALE_BENCH_TAG:-scale-bench}"
REGISTRY=gameplane-bench
OUT="${SCALE_BENCH_OUT:-${REPO}/tmp/scale-bench}"
KWOK_VERSION=v0.7.0
KWOK_URL="https://github.com/kubernetes-sigs/kwok/releases/download/${KWOK_VERSION}"
NODE_PORT=30080
GAME_IMAGE=busybox:1.36

# shellcheck source=deploy/kind/target.sh
. "${REPO}/deploy/kind/target.sh"
pass_file=""
trap 'rm -f "${pass_file}"; target_close' EXIT

kind_up() {
    target_need kind
    local kind_args=(--name "${CLUSTER}" --wait 120s)
    [ -z "${SCALE_BENCH_KIND_CONFIG:-}" ] || kind_args+=(--config "${SCALE_BENCH_KIND_CONFIG}")
    if kind get clusters | grep -qx "${CLUSTER}"; then
        echo "reusing kind cluster ${CLUSTER}"
    else
        kind create cluster "${kind_args[@]}"
    fi
}

up() {
    target_need docker kubectl helm
    if target_is_remote; then
        target_open ""
        target_claim
    else
        kind_up
        target_open "${CLUSTER}"
    fi

    local img
    # The agent runs in the real pods of the stability run (--soak).
    for img in operator api agent; do
        if [ "${SCALE_BENCH_SKIP_BUILD:-}" != 1 ]; then
            docker build -t "${REGISTRY}/${img}:${TAG}" -f "${REPO}/${img}/Dockerfile" "${REPO}"
        fi
        target_load "${REGISTRY}/${img}:${TAG}"
    done

    # The image of the simulated and real game pods. Loading it here spares the
    # node a pull from Docker Hub, which refuses anonymous pulls at times.
    docker image inspect "${GAME_IMAGE}" >/dev/null 2>&1 || docker pull "${GAME_IMAGE}" || {
        docker pull "mirror.gcr.io/library/${GAME_IMAGE}"
        docker tag "mirror.gcr.io/library/${GAME_IMAGE}" "${GAME_IMAGE}"
    }
    target_load "${GAME_IMAGE}"

    # A KWOK that a named cluster already has stays, also after `down`.
    if [ -z "$(kubectl get deployment -n kube-system kwok-controller --ignore-not-found -o name)" ]; then
        kubectl apply -f "${KWOK_URL}/kwok.yaml"
        kubectl label deployment -n kube-system kwok-controller "${TARGET_LABEL}=true"
    fi
    kubectl apply -f "${KWOK_URL}/stage-fast.yaml"
    kubectl rollout status -n kube-system deployment/kwok-controller --timeout=120s

    local values=()
    [ -z "${SCALE_BENCH_VALUES:-}" ] || values=(-f "${SCALE_BENCH_VALUES}")
    helm upgrade --install gameplane "${REPO}/charts/gameplane" \
        --namespace gameplane-system --create-namespace \
        --set image.registry="${REGISTRY}" --set image.tag="${TAG}" \
        --set image.pullPolicy=IfNotPresent \
        --set web.enabled=false --set ingress.enabled=false \
        --set api.db.driver=sqlite \
        --set defaultModuleSource.enabled=false \
        ${values[@]+"${values[@]}"} --wait --timeout 5m

    # A direct NodePort keeps port-forward overhead out of the API latencies.
    kubectl apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: scale-bench-api
  namespace: gameplane-system
spec:
  type: NodePort
  selector: $(kubectl get service -n gameplane-system gameplane-api -o jsonpath='{.spec.selector}')
  ports:
    - port: 8000
      targetPort: ingress
      nodePort: ${NODE_PORT}
EOF
}

run() {
    target_need go kubectl curl
    target_open "${CLUSTER}"
    local node_ip api_url="" extra=()
    if target_is_remote; then
        target_owned || { echo "Gameplane is not installed for the benchmark: run $0 up first" >&2; return 1; }
        api_url="${SCALE_BENCH_API_URL:-}"
        # The fault part kills the kube-apiserver process, which k3s and most
        # managed clusters do not have as a Pod on a node of their own.
        if [[ " $* " == *" --soak"* ]] &&
            [ -z "$(kubectl get pods --namespace kube-system --selector component=kube-apiserver -o name)" ]; then
            echo "no kube-apiserver Pod on ${KUBE_CONTEXT}: the run leaves out the restarts (--skip-restart)"
            extra=(--skip-restart)
        fi
    fi
    if [ -z "${api_url}" ]; then
        node_ip="$(kubectl get nodes --selector 'type!=kwok' \
            -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')"
        api_url="https://${node_ip%% *}:${NODE_PORT}"
    fi
    mkdir -p "${OUT}"
    # The panel serves HTTPS with a certificate of the install's own authority,
    # for the name of its Service and not for a node's address.
    kubectl get configmap -n gameplane-system gameplane-ca-bundle -o jsonpath='{.data.ca\.crt}' > "${OUT}/ca.crt"
    local address="${api_url#*://}"
    address="${address%%/*}"
    # The nodes open the port a moment after `up` created it.
    curl --fail --silent --show-error --max-time 10 --retry 10 --retry-delay 2 --retry-all-errors --output /dev/null \
        --cacert "${OUT}/ca.crt" --connect-to "::${address}" https://gameplane-api/healthz || {
        echo "cannot reach the API at ${api_url}; set SCALE_BENCH_API_URL" >&2
        return 1
    }
    pass_file="$(mktemp)"
    head -c 24 /dev/urandom | base64 | tr -d '/+=\n' > "${pass_file}"
    kubectl exec -i -n gameplane-system deploy/gameplane-api -- \
        /api bootstrap-admin --username=scale-bench-admin --password-stdin --force < "${pass_file}"
    (cd "${REPO}/test/e2e" && go build -o "${OUT}/scale-bench" ./cmd/scale-bench)
    "${OUT}/scale-bench" --context "${KUBE_CONTEXT}" \
        --api-url "${api_url}" --api-ca-file "${OUT}/ca.crt" \
        --admin-user scale-bench-admin --admin-password-file "${pass_file}" \
        --out "${OUT}" ${extra[@]+"${extra[@]}"} "$@"
}

down() {
    if ! target_is_remote; then
        target_need kind
        kind delete cluster --name "${CLUSTER}"
        return
    fi
    target_open ""
    # First the servers: KWOK must still run to end their simulated Pods.
    target_uninstall
    kubectl delete nodes,persistentvolumes --selector gameplane.local/scale-bench=true --ignore-not-found
    if [ -n "$(kubectl get deployment -n kube-system --selector "${TARGET_LABEL}=true" -o name)" ]; then
        kubectl delete -f "${KWOK_URL}/stage-fast.yaml" --ignore-not-found
        kubectl delete -f "${KWOK_URL}/kwok.yaml" --ignore-not-found
    fi
}

case "${1:-}" in
up) up ;;
run) shift; run "$@" ;;
down) down ;;
*) sed -n '2,20p' "${BASH_SOURCE[0]}" >&2; exit 2 ;;
esac
