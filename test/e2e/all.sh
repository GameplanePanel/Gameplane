#!/usr/bin/env bash
# Test every feature: run each CI e2e suite on a kind cluster of its own, one
# after another, and end with a result for every feature of FEATURES.md.
#
# Usage:
#   all.sh              every suite (`make test-all`)
#   all.sh <suite>...   only these (`make test-all SUITES="operator web-live"`)
#   all.sh test:<name>  one game test of buckets.sh, on a cluster of its own
#   all.sh list         print the suites
#   all.sh prepare      only build the images
#
# It creates and deletes kind clusters whose names start with `gameplane-`, on
# this machine only, and takes many hours. It refuses to start while one it
# needs exists. A failed suite does not stop the rest. test/e2e/hardware.py
# runs several of these at a time, as many as the machine has room for.
#
# Settings (environment):
#   ALL_OUT           new folder for the logs and report.md
#                     (default tmp/all-tests/<date and time>)
#   GAMES             real clients also join these games: "all" or a list such as
#                     "terraria,factorio". The default is the games CI covers; the
#                     others need up to 100 GB of downloads (run.sh join)
#   ALL_NAME          first part of the cluster names (default gameplane), so that
#                     two runs of different suites do not meet
#   ALL_PREPARED=1    the images are there already, from `all.sh prepare`
#   DNS_E2E_*         accounts for the hosted DNS providers (docs/contributing.md)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "${HERE}/../.." && pwd)"
OUT="${ALL_OUT:-${REPO}/tmp/all-tests/$(date +%Y%m%d-%H%M%S)}"
TAG=e2e
CLUSTER="${ALL_NAME:-gameplane}-e2e"
CLUSTER_B="${CLUSTER}-b"
UPGRADE="${ALL_NAME:-gameplane}-upgrade"
# These tests refuse any other name.
POSTGRES=gameplane-e2e
POSTGRES_HA=gameplane-postgres-ha
cd "${REPO}"

# matrix prints "<bucket> <parallel> <timeout>" for each leg of ci.yaml's e2e-go.
matrix() {
    python3 - <<'PY'
import yaml
with open(".github/workflows/ci.yaml", encoding="utf-8") as f:
    legs = yaml.safe_load(f)["jobs"]["e2e-go"]["strategy"]["matrix"]["include"]
for leg in legs:
    print(leg["bucket"], leg["parallel"], leg["test_timeout"])
PY
}

suites() {
    matrix | cut -d' ' -f1
    printf '%s\n' multicluster games upgrade upgrade-split upgrade-first-release postgres capture-overhead web-live \
        dr-drill compose helm-lint telemetry-default dev-loop
}

# gotest <log name> <parallel> <timeout> <regex>
gotest() {
    (cd "${HERE}" && GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_TAG="${TAG}" \
        ${prefix[@]+"${prefix[@]}"} go test -tags=e2e -count=1 -v -parallel "$2" -timeout "$3" -run "$4" . \
        2>&1) | tee -a "${OUT}/go-$1.log"
}

regex() { "${HERE}/buckets.sh" regex "$1"; }

up() { deploy/kind/e2e.sh up "${CLUSTER}" "${TAG}" "${1:-default}"; }

# bucket <name> <parallel> <timeout>, with the setup of ci.yaml's e2e-go steps.
bucket() {
    local name="$1" profile=default prefix=()
    export CLUSTER GAMEPLANE_E2E_CLUSTER="${CLUSTER}" CTX="kind-${CLUSTER}"
    case "${name}" in
    network-isolation | monitoring | features-network) export GAMEPLANE_E2E_CNI=cilium ;;
    wake-hostport) profile=two-node ;;
    management-placement | backup-preparation) profile=management ;;
    bundled-db) profile=bundled-db ;;
    esac
    up "${profile}"
    case "${name}" in network-isolation | monitoring) bash deploy/kind/monitoring.sh ;; esac
    case "${name}" in network-isolation | bundled-db-single) deploy/kind/cnpg.sh install ;; esac
    case "${name}" in
    network-isolation) prefix=(bash ../../deploy/kind/with-network-peers.sh) ;;
    bundled-db | bundled-db-single) export GAMEPLANE_E2E_BUNDLED_DB=1 ;;
    dns) export GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=minecraft-java ;;
    features-clusters) export GAMEPLANE_E2E_CLUSTER_B="${CLUSTER_B}" GAMEPLANE_E2E_REQUIRE_GATEWAY=1 ;;
    esac
    deploy/kind/features.sh "${name}" "${CLUSTER}" "${TAG}"
    gotest "${name}" "$2" "$3" "$(regex "${name}")"
    # Last in its cluster: this test empties the sign-in budget.
    if [ "${name}" = api-auth ]; then gotest ratelimit 1 5m "$(regex ratelimit)"; fi
}

postgres() {
    local name CLUSTER="${POSTGRES}"
    export GAMEPLANE_E2E_CLUSTER="${CLUSTER}"
    up postgres
    for name in api-auth api-roles api-rbac postgres-availability postgres-pitr; do
        if [ "${name}" != api-auth ]; then
            kubectl -n gameplane-system rollout restart deployment/gameplane-api
            kubectl -n gameplane-system rollout status deployment/gameplane-api --timeout=180s
            bash deploy/kind/wait-postgres-login-budget.sh "kind-${CLUSTER}"
        fi
        gotest "postgres-${name#postgres-}" 1 40m "$(regex "${name}")"
    done
    kind delete cluster --name "${CLUSTER}"
    GAMEPLANE_UPGRADE_DB=postgres deploy/kind/upgrade.sh up "${UPGRADE}" "${TAG}"
    GAMEPLANE_E2E_CLUSTER="${UPGRADE}" gotest postgres-upgrade 1 15m "$(regex postgres-upgrade)"
    kind delete cluster --name "${UPGRADE}"
    CLUSTER="${POSTGRES_HA}"
    up postgres-ha
    GAMEPLANE_E2E_CLUSTER="${CLUSTER}" gotest postgres-ha 1 20m "$(regex postgres-ha)"
}

upgrade() {
    deploy/kind/upgrade.sh up "${UPGRADE}" "${TAG}"
    GAMEPLANE_E2E_CLUSTER="${UPGRADE}" gotest upgrade 1 55m "$(regex upgrade)"
}

# From the last release whose main chart still has the optional features.
upgrade_split() {
    GAMEPLANE_UPGRADE_FROM=0.7.0 GAMEPLANE_UPGRADE_ADDONS=1 deploy/kind/upgrade.sh up "${UPGRADE}-split" "${TAG}"
    GAMEPLANE_E2E_CLUSTER="${UPGRADE}-split" gotest upgrade-split 1 55m "$(regex upgrade-split)"
}

# From the first public release, with stops on the way.
upgrade_first_release() {
    GAMEPLANE_UPGRADE_FROM=0.2.0-beta.3 GAMEPLANE_UPGRADE_ADDONS=1 deploy/kind/upgrade.sh up "${UPGRADE}-first" "${TAG}"
    GAMEPLANE_E2E_CLUSTER="${UPGRADE}-first" gotest upgrade-first-release 1 55m "$(regex upgrade-first-release)"
}

games() {
    export GAMEPLANE_E2E_CLUSTER="${CLUSTER}" GAMEPLANE_E2E_GAME_BOT=1
    if [ -n "${GAMES:-}" ]; then
        local status=0
        JOIN_OUT="${OUT}/games" test/e2e/run.sh join "${GAMES}" || status=$?
        cat "${OUT}"/games/*.log >"${OUT}/go-games.log"
        return "${status}"
    fi
    game_cluster
    gotest bot-fast 1 5h "$(regex bot-fast)"
}

# game_cluster starts a cluster with the images that the game tests need.
game_cluster() {
    game_images
    up
    kind load docker-image --name "${CLUSTER}" gameplane-test/wake-teeworlds:ci
}

game_images() {
    [ "${ALL_PREPARED:-}" != 1 ] || return 0
    docker build -t "gameplane-test/gameprobe:${TAG}" -f test/e2e/Dockerfile .
    docker build -t gameplane-test/wake-teeworlds:ci test/e2e/testdata/wake-burst
}

# game_test <test> joins or checks one game, in or out of CI's own list.
game_test() {
    export GAMEPLANE_E2E_CLUSTER="${CLUSTER}" GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=all
    game_cluster
    gotest "$1" 1 150m "^$1\$"
}

# prepare builds every image of the tests from this working tree.
prepare() {
    local image
    hack/submodules.sh init
    make e2e-images KIND_E2E_TAG="${TAG}"
    for image in sentinel capture-sidecar mcp-server sftp audit-syslog-bridge; do
        docker build -t "gameplane-test/${image}:${TAG}" -f "${image}/Dockerfile" .
    done
    docker build -t "gameplane-test/tunnel-frp:${TAG}" -f tunnel/Dockerfile.frp .
    docker build -t "gameplane-test/dns-hub:${TAG}" -f dns/Dockerfile.hub .
    docker build -t "gameplane-test/dns-manager:${TAG}" -f dns/Dockerfile.manager .
    docker build -t "gameplane-test/addon-installer:${TAG}" -f operator/Dockerfile.addon-installer .
    for image in $(hack/list-charts.sh); do helm dependency build "${image}"; done
}

web_live() {
    export GAMEPLANE_E2E_CLUSTER="${CLUSTER}"
    up
    gotest web-setup 1 15m '^(TestAPI_BootstrapAndLogin|TestE2E_ResticRepoReady)$'
    cd web
    npm ci
    bash e2e/install-chromium.sh
    npm run i18n:compile
    npm run i18n:manifest
    CI=1 GAMEPLANE_E2E_TARGET=live VITE_I18N_FIXTURES=1 ../hack/with-panel.sh --context "kind-${CLUSTER}" \
        npm run test:e2e:live 2>&1 | tee "${OUT}/web-live.log"
}

# The drill on the local images; deploy/kind/drill-values.yaml names their tag.
drill() {
    local archive="${OUT}/drill-images.tar" status=0
    docker save -o "${archive}" gameplane-test/{operator,api,agent,sentinel}:e2e
    DR_VALUES=deploy/kind/drill-values.yaml DR_REPORT="${OUT}/disaster-recovery-report.json" \
        DR_NODE_SETUP="kind load image-archive ${archive} --name" deploy/kind/disaster-recovery-drill.sh || status=$?
    rm -f "${OUT:?}/drill-images.tar"
    return "${status}"
}

compose() {
    local file=deploy/standalone/compose.yaml status=0
    docker compose -f "${file}" up -d --build || status=$?
    if [ "${status}" = 0 ]; then python3 deploy/standalone/smoke.py || status=$?; fi
    docker compose -f "${file}" down --volumes
    return "${status}"
}

helm_lint() {
    helm lint charts/gameplane --set-string image.tag=dev,api.accessResetCheckpoint=fresh,api.db.driver=sqlite
    local chart script
    for chart in $(hack/list-charts.sh); do
        helm dependency build "${chart}"
        helm lint "${chart}" --values "${chart}/ci/lint-values.yaml"
    done
    for script in charts/gameplane-*/tests/*.sh; do bash "${script}"; done
}

# job <name in ci.yaml> <command>... keeps the output and result as that job's log.
job() {
    local log="${OUT}/job-${1// /_}.log" status
    shift
    set +e # and on again inside, so the command still stops at its first error
    (set -e; "$@") 2>&1 | tee "${log}"
    status="${PIPESTATUS[0]}"
    set -e
    if [ "${status}" = 0 ]; then echo "result: passed"; else echo "result: failed"; fi >>"${log}"
    return "${status}"
}

run() {
    case "$1" in
    multicluster)
        up
        # e2e.sh selects the cluster it made last.
        deploy/kind/e2e.sh up "${CLUSTER_B}" "${TAG}"
        kubectl config use-context "kind-${CLUSTER}"
        export GAMEPLANE_E2E_CLUSTER="${CLUSTER}" GAMEPLANE_E2E_CLUSTER_B="${CLUSTER_B}"
        export GAMEPLANE_E2E_REQUIRE_GATEWAY=1
        gotest multicluster 1 45m "$(regex multicluster)"
        ;;
    games) games ;;
    upgrade) job "e2e upgrade" upgrade ;;
    upgrade-split) upgrade_split ;;
    upgrade-first-release) upgrade_first_release ;;
    postgres) job "e2e postgres" postgres ;;
    capture-overhead)
        up
        GAMEPLANE_E2E_CLUSTER="${CLUSTER}" GAMEPLANE_E2E_GAME_BOT=1 \
            gotest capture-overhead 1 40m "$(regex capture-overhead)"
        ;;
    web-live) web_live ;;
    dr-drill) job "e2e disaster recovery drill (kind)" drill ;;
    compose) job "standalone Compose smoke" compose ;;
    helm-lint) job "helm lint" helm_lint ;;
    telemetry-default) job "telemetry default gate" sh hack/check-telemetry-default.sh ;;
    test:*) game_test "${1#test:}" ;;
    dev-loop) job "e2e local dev loop (kind)" deploy/kind/dev-loop-check.sh ;;
    *) bucket "$@" ;;
    esac
}

# clusters_of <suite> prints the clusters that the suite creates.
clusters_of() {
    case "$1" in
    postgres) echo "${POSTGRES} ${UPGRADE} ${POSTGRES_HA}" ;;
    upgrade) echo "${UPGRADE}" ;;
    upgrade-split) echo "${UPGRADE}-split" ;;
    upgrade-first-release) echo "${UPGRADE}-first" ;;
    dr-drill) echo "gameplane-dr-old gameplane-dr-new" ;;
    dev-loop) echo gameplane-dev ;;
    compose | helm-lint | telemetry-default) ;;
    multicluster | features-clusters) echo "${CLUSTER} ${CLUSTER_B}" ;;
    *) echo "${CLUSTER}" ;;
    esac
}

clean() {
    local suite name
    for suite in "${picked[@]}"; do
        for name in $(clusters_of "${suite}"); do
            kind delete cluster --name "${name}" >/dev/null 2>&1 || true
        done
    done
}

known="$(suites)"
if [ "${1:-}" = list ]; then
    echo "${known}"
    exit 0
fi
if [ "${1:-}" = prepare ]; then
    prepare
    game_images
    exit 0
fi
picked=("$@")
if [ "$#" = 0 ]; then mapfile -t picked <<<"${known}"; fi
for name in "${picked[@]}"; do
    if [[ "${name}" == test:* ]] && grep -q "^func ${name#test:}(" "${HERE}"/*_test.go; then continue; fi
    grep -qx -- "${name}" <<<"${known}" || {
        echo "no suite ${name}. Suites: $(paste -sd' ' <<<"${known}")" >&2
        exit 2
    }
done
if [ -n "${REMOTE_KUBECONFIG:-}${REMOTE_CONTEXT:-}" ]; then
    echo "all.sh creates its own kind clusters. On a named cluster use make test-e2e CLUSTER=remote" >&2
    exit 2
fi
for name in $(for suite in "${picked[@]}"; do clusters_of "${suite}"; done | tr ' ' '\n' | sort -u); do
    if grep -qx "${name}" <<<"$(kind get clusters 2>/dev/null)"; then
        echo "kind cluster ${name} exists and would be deleted; remove it first: kind delete cluster --name ${name}" >&2
        exit 1
    fi
done
if [ -n "$(ls -A "${OUT}" 2>/dev/null)" ]; then
    echo "${OUT} already has files; choose a new folder with ALL_OUT" >&2
    exit 2
fi
mkdir -p "${OUT}"
OUT="$(cd "${OUT}" && pwd)"

# A kubeconfig of its own, so no other cluster can be reached by accident.
export KUBECONFIG="${OUT}/kubeconfig"
trap clean EXIT
if [ "${ALL_PREPARED:-}" = 1 ]; then
    # Other runs may share this working tree, and `helm dependency build`
    # rewrites files they are reading. prepare has built them all, so skip it.
    mkdir "${OUT}/bin"
    printf '#!/bin/sh\n[ "$1 $2" != "dependency build" ] || exit 0\nexec "%s" "$@"\n' "$(command -v helm)" >"${OUT}/bin/helm"
    chmod +x "${OUT}/bin/helm"
    export PATH="${OUT}/bin:${PATH}"
else
    prepare
fi

failed=""
for name in "${picked[@]}"; do
    echo "=== ${name}"
    parallel="" timeout=""
    read -r _ parallel timeout < <(matrix | grep "^${name} ") || true
    # A subshell for each suite: its settings end with it.
    set +e
    (set -e; run "${name}" "${parallel}" "${timeout}")
    status=$?
    set -e
    [ "${status}" = 0 ] || failed="${failed} ${name}"
    clean
done

python3 hack/feature_report.py logs "${OUT}" >"${OUT}/report.md" || true
cat "${OUT}/report.md"
echo "Logs and report: ${OUT}"
if [ -n "${failed}" ]; then
    echo "failed suites:${failed}" >&2
    exit 1
fi
