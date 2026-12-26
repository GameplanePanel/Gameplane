#!/usr/bin/env bash
# MetalLB install shared by up.sh and e2e.sh. Source it, do not run it: it
# calls the caller's `kubectl`, which up.sh pins to its own context.

# MetalLB manifest pin. Bumping it is a deliberate edit — never fetch a
# floating ref, or a CI run silently changes its load-balancer implementation.
METALLB_VERSION="v0.14.9"

install_metallb() {
    local attempt
    if kubectl get namespace metallb-system >/dev/null 2>&1; then
        echo "MetalLB already installed — skipping"
        return 0
    fi
    echo "installing MetalLB ${METALLB_VERSION}"
    # Retry: the manifest comes from a public site, and a single failed
    # download must not abort the whole bootstrap. Applying again is safe.
    for attempt in 1 2 3 4; do
        if kubectl apply -f \
            "https://raw.githubusercontent.com/metallb/metallb/${METALLB_VERSION}/config/manifests/metallb-native.yaml"; then
            break
        fi
        if [ "${attempt}" = 4 ]; then
            echo "MetalLB install failed" >&2
            return 1
        fi
        echo "  retrying MetalLB install (attempt ${attempt}/4)"
        sleep $((attempt * 10))
    done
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
