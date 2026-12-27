#!/usr/bin/env bash
# MetalLB install shared by up.sh and e2e.sh. Source it, do not run it: it
# calls the caller's `kubectl`, which up.sh pins to its own context.

# shellcheck source=deploy/kind/apply-remote.sh
source "$(dirname "${BASH_SOURCE[0]}")/apply-remote.sh"

# MetalLB manifest pin. Bumping it is a deliberate edit — never fetch a
# floating ref, or a CI run silently changes its load-balancer implementation.
METALLB_VERSION="v0.14.9"

# wait_metallb_rollout <workload> <component>
# Both images exist only on quay.io, so there is no mirror to fall back to. A
# runner that cannot pull from it for a few minutes gets three rounds. A new
# Pod starts without the pull delay the kubelet built up for the old one.
wait_metallb_rollout() {
    local workload="$1" selector="app=metallb,component=$2" attempt
    for attempt in 1 2 3; do
        if kubectl rollout status --namespace metallb-system "${workload}" --timeout=180s; then
            return 0
        fi
        echo "  MetalLB ${workload} is not ready (attempt ${attempt}/3)" >&2
        kubectl describe pods --namespace metallb-system --selector="${selector}" >&2 || true
        if [ "${attempt}" -lt 3 ]; then
            kubectl delete pods --namespace metallb-system --selector="${selector}" \
                --field-selector=status.phase=Pending >&2 || true
        fi
    done
    return 1
}

install_metallb() {
    if kubectl get namespace metallb-system >/dev/null 2>&1; then
        echo "MetalLB already installed — skipping"
        return 0
    fi
    echo "installing MetalLB ${METALLB_VERSION}"
    apply_remote_manifest \
        "https://raw.githubusercontent.com/metallb/metallb/${METALLB_VERSION}/config/manifests/metallb-native.yaml"
    wait_metallb_rollout deployment/controller controller
    # `kubectl wait --selector` exits 1 with "no matching resources found" when
    # the selector matches nothing *at call time* — it does not poll for the
    # first match — which under `set -e` aborts the whole bootstrap. Wait for
    # the DaemonSet to materialise first; rollout status does poll.
    wait_metallb_rollout daemonset/speaker speaker
    kubectl wait --namespace metallb-system \
        --for=condition=Ready pod \
        --selector=component=speaker \
        --timeout=180s
}
