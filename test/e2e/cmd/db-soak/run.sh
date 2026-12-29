#!/usr/bin/env bash
# Run db-soak, the long test of the bundled PostgreSQL database (README.md), on
# a kind cluster this script creates, or on an existing disposable cluster
# named by REMOTE_KUBECONFIG and REMOTE_CONTEXT (deploy/kind/target.sh).
#
#   run.sh start [duration] [commit]   install and start (default 24h, HEAD)
#   run.sh status                      is it running, and its last log lines
#   run.sh wait                        wait for the end, then do the same as result
#   run.sh result                      print the result; fails unless it passed
#   run.sh down                        remove it
#
# The run itself is a Job in the cluster. On a named cluster this machine can
# be switched off meanwhile; a kind cluster needs it on for the whole run.
# The commit must be on master, because the panel runs the image published for
# it. The chart comes from that commit too, not from the working tree.
#
# Environment:
#   DB_SOAK_CLUSTER   kind cluster name (default gameplane-soak)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "${HERE}/../../../.." && pwd)"
CLUSTER="${DB_SOAK_CLUSTER:-gameplane-soak}"
NS=gameplane-soak # fixed in job.yaml
IMAGE=gameplanepanel/gameplane/api

# shellcheck source=deploy/kind/target.sh
. "${REPO}/deploy/kind/target.sh"
scratch=""
trap 'rm -rf "${scratch}"; target_close' EXIT

published() { # tag
    local token
    token="$(curl -fsS "https://ghcr.io/token?scope=repository:${IMAGE}:pull" | jq -r .token)" || return 1
    curl -fsS -o /dev/null -H "Authorization: Bearer ${token}" \
        -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json' \
        "https://ghcr.io/v2/${IMAGE}/manifests/$1"
}

start() {
    local duration="${1:-24h}" commit tag password
    target_need git kubectl helm curl jq openssl
    if ! [[ "${duration}" =~ ^(([0-9]+)h)?(([0-9]+)m)?$ ]] ||
        [ $((10#0${BASH_REMATCH[2]} * 60 + 10#0${BASH_REMATCH[4]})) -lt 45 ]; then
        echo "the duration must look like 24h or 90m, and be at least 45m: the first loss of the database comes after 30m" >&2
        return 2
    fi
    commit="$(git -C "${REPO}" rev-parse --verify "${2:-HEAD}^{commit}")"
    tag="sha-$(git -C "${REPO}" rev-parse --short=7 "${commit}")"
    published "${tag}" || {
        echo "no published panel image ${tag}: name a commit that is on master" >&2
        return 1
    }
    if ! target_is_remote; then
        target_need kind
        # One worker for each copy of the database.
        kind get clusters 2>/dev/null | grep -qx "${CLUSTER}" ||
            kind create cluster --name "${CLUSTER}" --wait 120s --config - <<'YAML'
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes: [{ role: control-plane }, { role: worker }, { role: worker }, { role: worker }]
YAML
    fi
    target_open "${CLUSTER}"
    if [ -n "$(kubectl get namespace "${NS}" --ignore-not-found -o name)" ]; then
        echo "namespace ${NS} exists on ${KUBE_CONTEXT}: read the earlier result, then run $0 down" >&2
        return 1
    fi
    if [ -z "$(kubectl get crd clusters.postgresql.cnpg.io --ignore-not-found -o name)" ]; then
        "${REPO}/deploy/kind/cnpg.sh" install
    fi

    scratch="$(mktemp -d)"
    git -C "${REPO}" archive "${commit}" charts | tar -x -C "${scratch}"
    kubectl create namespace "${NS}"
    kubectl label namespace "${NS}" "${TARGET_LABEL}=true"
    # Only a panel: it touches no other Gameplane on the cluster.
    helm install gameplane-soak "${scratch}/charts/gameplane" --namespace "${NS}" \
        --set operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false \
        --set api.db.driver=postgres --set-string image.tag="${tag}" --wait --timeout 10m
    password="$(openssl rand -hex 16)"
    printf '%s' "${password}" | kubectl -n "${NS}" create secret generic db-soak-admin --from-file=password=/dev/stdin
    printf '%s' "${password}" | kubectl -n "${NS}" exec -i deploy/gameplane-api -c api -- \
        /api bootstrap-admin --username=admin --password-stdin --force
    sed -e "s/GAMEPLANE_COMMIT/${commit}/" -e "s/value: 24h\$/value: ${duration}/" "${HERE}/job.yaml" | kubectl apply -f -

    echo "waiting for the run to start (it builds the tool first)"
    local attempt line
    for attempt in $(seq 90); do
        line="$(kubectl -n "${NS}" logs job/db-soak 2>/dev/null | grep 'started: ' || true)"
        if [ -n "${line}" ]; then
            echo "${line}"
            echo "Started on ${KUBE_CONTEXT}. The result is ready after ${duration}."
            return 0
        fi
        [ "$(job_state)" = running ] || break
        sleep 10
    done
    echo "the run did not start (${attempt} checks):" >&2
    kubectl -n "${NS}" get pods >&2
    kubectl -n "${NS}" logs job/db-soak --tail=20 >&2 || true
    return 1
}

job_state() {
    case "$(kubectl -n "${NS}" get job db-soak -o jsonpath='{.status.conditions[?(@.status=="True")].type}')" in
    *Failed*) echo failed ;;
    *Complete*) echo passed ;;
    *) echo running ;;
    esac
}

status() {
    target_open "${CLUSTER}"
    echo "db-soak: $(job_state)"
    kubectl -n "${NS}" logs job/db-soak --tail=5
}

# finish waits for the end of the run. A cluster that does not answer for a
# moment is no end.
finish() {
    target_open "${CLUSTER}"
    while [ "$(job_state 2>/dev/null)" = running ]; do sleep 60; done
    print_result
}

result() {
    target_open "${CLUSTER}"
    print_result
}

print_result() {
    local state
    state="$(job_state)"
    kubectl -n "${NS}" get configmap db-soak-result -o jsonpath='{.data.summary\.txt}' || true
    echo
    [ "${state}" != running ] || echo "db-soak is still running: this is the result so far, not the final one" >&2
    [ "${state}" = passed ]
}

down() {
    if ! target_is_remote; then
        target_need kind
        kind delete cluster --name "${CLUSTER}"
        return
    fi
    target_open ""
    if ! kubectl get namespace --selector "${TARGET_LABEL}=true" -o name | grep -qx "namespace/${NS}"; then
        echo "no database test installed by this script on ${KUBE_CONTEXT}" >&2
        return 1
    fi
    helm uninstall gameplane-soak --namespace "${NS}" --ignore-not-found
    kubectl delete namespace "${NS}" --timeout=300s
    echo "CloudNativePG stays installed; without other databases on the cluster, remove it with: helm uninstall cnpg -n cnpg-system"
}

case "${1:-}" in
start) shift; start "$@" ;;
status) status ;;
wait) finish ;;
result) result ;;
down) down ;;
*) sed -n '2,19p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//' >&2; exit 2 ;;
esac
