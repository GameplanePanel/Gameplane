#!/usr/bin/env bash
# MetalLB install shared by up.sh and e2e.sh. Source it, do not run it: it
# calls the caller's `kubectl`, which up.sh pins to its own context.

# shellcheck source=deploy/kind/apply-remote.sh
source "$(dirname "${BASH_SOURCE[0]}")/apply-remote.sh"

# MetalLB manifest pin. Bumping it is a deliberate edit — never fetch a
# floating ref, or a CI run silently changes its load-balancer implementation.
METALLB_VERSION="v0.14.9"

install_metallb() {
    if kubectl get namespace metallb-system >/dev/null 2>&1; then
        echo "MetalLB already installed — skipping"
        return 0
    fi
    echo "installing MetalLB ${METALLB_VERSION}"
    apply_remote_manifest \
        "https://raw.githubusercontent.com/metallb/metallb/${METALLB_VERSION}/config/manifests/metallb-native.yaml"
    kubectl wait --namespace metallb-system \
        --for=condition=Available deployment/controller --timeout=180s
    # `kubectl wait --selector` exits 1 with "no matching resources found" when
    # the selector matches nothing *at call time* — it does not poll for the
    # first match — which under `set -e` aborts the whole bootstrap. Wait for
    # the DaemonSet to materialise first; rollout status does poll.
    kubectl rollout status --namespace metallb-system \
        daemonset/speaker --timeout=180s
    kubectl wait --namespace metallb-system \
        --for=condition=Ready pod \
        --selector=component=speaker \
        --timeout=180s
}
