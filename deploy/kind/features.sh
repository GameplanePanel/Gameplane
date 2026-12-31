#!/usr/bin/env bash
# Install what a features-* bucket (test/e2e/buckets.sh) needs beside the
# default test install. Run it after `deploy/kind/e2e.sh up`; every other
# bucket name does nothing. kind clusters only.
#
# Usage:
#   deploy/kind/features.sh <bucket> [cluster] [tag]
#
# The network bucket has no step here: its cluster starts with
# GAMEPLANE_E2E_CNI=cilium.
set -euo pipefail

bucket="${1:?usage: features.sh <bucket> [cluster] [tag]}"
cluster="${2:-gameplane-e2e}"
tag="${3:-e2e}"
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
export CTX="kind-${cluster}"

case "${bucket}" in
features-content)
    # The official modules, for the catalogue checks and the signed bundle.
    git submodule update --init modules
    python3 -c 'import yaml' || { echo "missing: PyYAML (pip install pyyaml)" >&2; exit 1; }
    for tool in oras cosign; do
        command -v "${tool}" >/dev/null || { echo "missing: ${tool}" >&2; exit 1; }
    done
    # The test install leaves the dashboard out; one test turns it on.
    docker build -t "gameplane-test/web:${tag}" -f web/Dockerfile .
    kind load docker-image "gameplane-test/web:${tag}" --name "${cluster}"
    ;;
features-alerts) bash deploy/kind/monitoring.sh ;;
features-storage) bash deploy/kind/csi-snapshots.sh ;;
features-clusters)
    deploy/kind/e2e.sh up "${GAMEPLANE_E2E_CLUSTER_B:-gameplane-e2e-b}" "${tag}"
    # e2e.sh leaves the new cluster selected.
    kubectl config use-context "${CTX}"
    ;;
esac
