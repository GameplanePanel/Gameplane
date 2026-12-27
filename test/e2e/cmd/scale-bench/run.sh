#!/usr/bin/env bash
# Run the Gameplane scalability benchmark on a disposable kind cluster.
#
#   run.sh up                 create the cluster, build and install Gameplane and KWOK
#   run.sh run [flags...]     run scale-bench (flags are passed to the tool; --soak 24h
#                             runs the stability test instead of the size steps)
#   run.sh down               delete the cluster
#
# Environment:
#   SCALE_BENCH_CLUSTER       kind cluster name (default gameplane-scale)
#   SCALE_BENCH_TAG           image tag to build and install (default scale-bench)
#   SCALE_BENCH_SKIP_BUILD=1  install images that already exist locally
#   SCALE_BENCH_VALUES        extra Helm values file, for example larger resources
#   SCALE_BENCH_KIND_CONFIG   kind config file, for example to restrict oom_score_adj
#                             in an environment without CAP_SYS_RESOURCE
#   SCALE_BENCH_OUT           result directory (default tmp/scale-bench in the repository)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "${HERE}/../../../.." && pwd)"
CLUSTER="${SCALE_BENCH_CLUSTER:-gameplane-scale}"
TAG="${SCALE_BENCH_TAG:-scale-bench}"
CONTEXT="kind-${CLUSTER}"
REGISTRY=gameplane-bench
OUT="${SCALE_BENCH_OUT:-${REPO}/tmp/scale-bench}"
KWOK_VERSION=v0.7.0
KWOK_URL="https://github.com/kubernetes-sigs/kwok/releases/download/${KWOK_VERSION}"
NODE_PORT=30080
GAME_IMAGE=busybox:1.36

k() { kubectl --context "${CONTEXT}" "$@"; }

need() {
    for tool in "$@"; do
        command -v "${tool}" >/dev/null || { echo "${tool} is required" >&2; exit 1; }
    done
}

up() {
    need docker kind kubectl helm
    local kind_args=(--name "${CLUSTER}" --wait 120s)
    [ -z "${SCALE_BENCH_KIND_CONFIG:-}" ] || kind_args+=(--config "${SCALE_BENCH_KIND_CONFIG}")
    if kind get clusters | grep -qx "${CLUSTER}"; then
        echo "reusing kind cluster ${CLUSTER}"
    else
        kind create cluster "${kind_args[@]}"
    fi

    local img
    # The agent runs in the real pods of the stability run (--soak).
    for img in operator api agent; do
        if [ "${SCALE_BENCH_SKIP_BUILD:-}" != 1 ]; then
            docker build -t "${REGISTRY}/${img}:${TAG}" -f "${REPO}/${img}/Dockerfile" "${REPO}"
        fi
        kind load docker-image "${REGISTRY}/${img}:${TAG}" --name "${CLUSTER}"
    done

    # The image of the simulated and real game pods. Loading it here spares the
    # node a pull from Docker Hub, which refuses anonymous pulls at times.
    docker image inspect "${GAME_IMAGE}" >/dev/null 2>&1 || docker pull "${GAME_IMAGE}" || {
        docker pull "mirror.gcr.io/library/${GAME_IMAGE}"
        docker tag "mirror.gcr.io/library/${GAME_IMAGE}" "${GAME_IMAGE}"
    }
    # Docker's containerd image store keeps the index of every platform of a
    # pulled image but only this machine's layers, and `kind load docker-image`
    # then fails on the layers it does not have ("content digest ... not
    # found"). An archive of this machine's platform alone loads everywhere.
    # In a subshell, so that the archive is removed also when a step fails.
    (
        archive="$(mktemp)"
        trap 'rm -f "${archive}"' EXIT
        arch="$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}')"
        docker save --platform "${arch}" -o "${archive}" "${GAME_IMAGE}" 2>/dev/null \
            || docker save -o "${archive}" "${GAME_IMAGE}"
        kind load image-archive "${archive}" --name "${CLUSTER}"
    )

    k apply -f "${KWOK_URL}/kwok.yaml"
    k apply -f "${KWOK_URL}/stage-fast.yaml"
    k rollout status -n kube-system deployment/kwok-controller --timeout=120s

    local values=()
    [ -z "${SCALE_BENCH_VALUES:-}" ] || values=(-f "${SCALE_BENCH_VALUES}")
    helm upgrade --install gameplane "${REPO}/charts/gameplane" --kube-context "${CONTEXT}" \
        --namespace gameplane-system --create-namespace \
        --set image.registry="${REGISTRY}" --set image.tag="${TAG}" \
        --set image.pullPolicy=IfNotPresent \
        --set web.enabled=false --set ingress.enabled=false \
        --set api.db.driver=sqlite \
        --set defaultModuleSource.enabled=false \
        "${values[@]}" --wait --timeout 5m

    # A direct NodePort keeps port-forward overhead out of the API latencies.
    k apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: scale-bench-api
  namespace: gameplane-system
spec:
  type: NodePort
  selector: $(k get service -n gameplane-system gameplane-api -o jsonpath='{.spec.selector}')
  ports:
    - port: 8000
      targetPort: ingress
      nodePort: ${NODE_PORT}
EOF
}

run() {
    need go kubectl docker
    local node_ip
    node_ip="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "${CLUSTER}-control-plane")"
    mkdir -p "${OUT}"
    pass_file="$(mktemp)"
    trap 'rm -f "${pass_file}"' EXIT
    # The panel serves HTTPS with a certificate of the install's own authority.
    k get configmap -n gameplane-system gameplane-ca-bundle -o jsonpath='{.data.ca\.crt}' > "${OUT}/ca.crt"
    head -c 24 /dev/urandom | base64 | tr -d '/+=\n' > "${pass_file}"
    k exec -i -n gameplane-system deploy/gameplane-api -- \
        /api bootstrap-admin --username=scale-bench-admin --password-stdin --force < "${pass_file}"
    (cd "${REPO}/test/e2e" && go build -o "${OUT}/scale-bench" ./cmd/scale-bench)
    "${OUT}/scale-bench" --context "${CONTEXT}" \
        --api-url "https://${node_ip}:${NODE_PORT}" --api-ca-file "${OUT}/ca.crt" \
        --admin-user scale-bench-admin --admin-password-file "${pass_file}" \
        --out "${OUT}" "$@"
}

case "${1:-}" in
up) up ;;
run) shift; run "$@" ;;
down) need kind; kind delete cluster --name "${CLUSTER}" ;;
*) sed -n '2,18p' "${BASH_SOURCE[0]}" >&2; exit 2 ;;
esac
