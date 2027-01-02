#!/usr/bin/env bash
# Install CloudNativePG, which runs the bundled panel database (spec 055), into
# the cluster the current kube context points at.
#
# Usage:
#   deploy/kind/cnpg.sh install [chart-version]
#   deploy/kind/cnpg.sh version
#   deploy/kind/cnpg.sh previous-chart
#
# KUBE_CONTEXT names another context than the current one.
#
# This file is the one place that names the CloudNativePG version the project
# tests with. hack/check-doc-versions.sh compares the install guides with it.

set -euo pipefail

# Chart 0.30.0 installs CloudNativePG 1.31.0. Bump both together.
CNPG_CHART_VERSION="0.30.0"
CNPG_VERSION="1.31.0"
# The newest chart of the previous CloudNativePG minor version (1.30.2), the
# oldest the bundled database supports. The bundled-db e2e profile starts on
# it, and TestBundledDB_CloudNativePGUpgrade moves to the version above.
CNPG_PREVIOUS_CHART_VERSION="0.29.2"
CNPG_CHART_REPO="https://cloudnative-pg.github.io/charts"

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing: $1" >&2; exit 1; }; }

case "${1:-install}" in
version)
    echo "${CNPG_VERSION}"
    ;;
previous-chart)
    echo "${CNPG_PREVIOUS_CHART_VERSION}"
    ;;
install)
    need helm
    need kubectl
    if [ -n "${KUBE_CONTEXT:-}" ]; then
        helm() { command helm --kube-context "${KUBE_CONTEXT}" "$@"; }
        kubectl() { command kubectl --context "${KUBE_CONTEXT}" "$@"; }
    fi
    chart_version="${2:-${CNPG_CHART_VERSION}}"
    echo "installing CloudNativePG chart ${chart_version}"
    # Retry: the chart repository is a public site and a single failed
    # download must not fail a whole test job.
    for attempt in 1 2 3; do
        if helm upgrade --install cnpg cloudnative-pg \
            --repo "${CNPG_CHART_REPO}" --version "${chart_version}" \
            --namespace cnpg-system --create-namespace \
            --wait --timeout 5m; then
            break
        fi
        if [ "${attempt}" = 3 ]; then
            echo "CloudNativePG install failed" >&2
            kubectl -n cnpg-system get pods,events >&2 || true
            exit 1
        fi
        echo "  retrying CloudNativePG install (attempt ${attempt}/3)"
        sleep $((attempt * 10))
    done
    # The chart's --wait covers the Deployment; the webhook answers a moment later.
    kubectl wait --for=condition=Established --timeout=60s \
        crd/clusters.postgresql.cnpg.io crd/databaseroles.postgresql.cnpg.io
    ;;
*)
    echo "usage: $0 install [chart-version] | version | previous-chart" >&2
    exit 2
    ;;
esac
