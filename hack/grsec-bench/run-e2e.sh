#!/usr/bin/env bash
# Runs inside the test VM: every e2e bucket on a fresh kind cluster, with the
# settings .github/workflows/ci.yaml uses. Usage: run-e2e.sh [bucket...]
# Writes ~/results/buckets.tsv (name, PASS|FAIL|SKIP, seconds) and logs.
set -uo pipefail
OUT="$HOME/results"
TEST="" # the game test being run, for buckets that run one test per cluster
mkdir -p "$OUT"
rm -f "$OUT/complete"
cd "$HOME/gameplane" || exit 1
export GOTOOLCHAIN=auto GAMEPLANE_E2E_REUSE_CLUSTER=1

# bucket: parallel, test timeout, e2e.sh profile, CNI
spec() {
    case "$1" in
    operator) echo 8 20m default kindnet ;;
    api-auth) echo 4 15m default kindnet ;;
    api-roles) echo 3 10m default kindnet ;;
    api-rbac) echo 4 10m default kindnet ;;
    api-agent) echo 4 15m default kindnet ;;
    api-mods) echo 2 15m default kindnet ;;
    ratelimit) echo 1 5m default kindnet ;;
    telemetry) echo 1 45m default kindnet ;;
    optional-components) echo 1 35m default kindnet ;;
    restricted-workloads) echo 1 25m default kindnet ;;
    wake-hostport) echo 1 15m two-node kindnet ;;
    network-isolation) echo 1 25m default cilium ;;
    monitoring) echo 1 20m default cilium ;;
    management-placement) echo 1 30m management kindnet ;;
    backup-preparation) echo 1 15m management kindnet ;;
    backup-archives) echo 2 30m default kindnet ;;
    recovery) echo 1 20m default kindnet ;;
    standalone) echo 1 30m default kindnet ;;
    sftp) echo 1 20m default kindnet ;;
    themes) echo 1 35m default kindnet ;;
    dns) echo 4 30m default kindnet ;;
    bundled-db) echo 1 100m bundled-db kindnet ;;
    bundled-db-single) echo 1 30m default kindnet ;;
    postgres-availability | postgres-pitr) echo 1 15m postgres kindnet ;;
    postgres-ha) echo 1 20m postgres-ha kindnet ;;
    postgres-upgrade) echo 1 15m previous-release kindnet ;;
    upgrade) echo 1 55m previous-release kindnet ;;
    multicluster) echo 4 45m default kindnet ;;
    capture-overhead | bot-fast | bot-heavy) echo 1 40m default kindnet ;;
    *) return 1 ;;
    esac
}

# A bucket added to buckets.sh must be added above, not silently left out.
all="$(test/e2e/buckets.sh buckets)" || exit 1
for b in $all; do
    spec "$b" >/dev/null || { echo "run-e2e.sh has no settings for bucket '$b'; add it to spec()" >&2; exit 1; }
done
[ $# -gt 0 ] || set -- $all

bring_up() {
    local bucket="$1" profile="$2" cni="$3"
    if [ "$profile" = previous-release ]; then
        deploy/kind/upgrade.sh up "$CLUSTER" e2e || return 1
        if [ "$bucket" = upgrade ]; then CLUSTER="$CLUSTER" CTX="kind-$CLUSTER" bash deploy/kind/argocd.sh || return 1; fi
    else
        GAMEPLANE_E2E_CNI="$cni" deploy/kind/e2e.sh up "$CLUSTER" e2e "$profile" || return 1
    fi
    kubectl config use-context "kind-$CLUSTER" || return 1
    case "$bucket" in
    monitoring | network-isolation) CTX="kind-$CLUSTER" bash deploy/kind/monitoring.sh || return 1 ;;
    multicluster)
        deploy/kind/e2e.sh up "$CLUSTER-b" e2e || return 1
        kubectl config use-context "kind-$CLUSTER" || return 1 ;;
    esac
    case "$bucket" in
    network-isolation | bundled-db-single) bash deploy/kind/cnpg.sh install || return 1 ;;
    esac
    if [ "$TEST" = TestColdWakeFleet_ConcurrentJoins ]; then
        docker build -t gameplane-test/wake-teeworlds:ci test/e2e/testdata/wake-burst || return 1
        kind load docker-image --name "$CLUSTER" gameplane-test/wake-teeworlds:ci || return 1
    fi
}

go_test() {
    local bucket="$1" parallel="$2" timeout="$3" regex="$4"
    local vars=(CLUSTER="$CLUSTER" GAMEPLANE_E2E_CLUSTER="$CLUSTER") prefix=()
    case "$bucket" in
    bundled-db | bundled-db-single) vars+=(GAMEPLANE_E2E_BUNDLED_DB=1) ;;
    dns) vars+=(GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=minecraft-java) ;;
    bot-fast | bot-heavy) vars+=(GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=all GAMEPLANE_E2E_WAKE_REPORTS="$OUT/wake-reports") ;;
    capture-overhead) vars+=(GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_ARTIFACT_DIR="$OUT/capture-overhead") ;;
    recovery) vars+=(GAMEPLANE_RECOVERY_REPORT_DIR="$OUT/recovery") ;;
    multicluster) vars+=(GAMEPLANE_E2E_CLUSTER_B="$CLUSTER-b" GAMEPLANE_E2E_REQUIRE_GATEWAY=1) ;;
    upgrade) vars+=(GAMEPLANE_E2E_ARGOCD=1) ;;
    network-isolation) prefix=(bash ../../deploy/kind/with-network-peers.sh) ;;
    esac
    (cd test/e2e && env "${vars[@]}" "${prefix[@]}" \
        go test -tags=e2e -count=1 -timeout "$timeout" -v -parallel "$parallel" -run "$regex" ./...)
}

post_check() {
    [ "$1" != postgres-availability ] || bash deploy/kind/check-postgres-secret.sh "kind-$CLUSTER"
}

# run <label> <bucket> <regex>
run() {
    local label="$1" bucket="$2" regex="$3" log="$OUT/$1.log" start=$SECONDS status=FAIL
    local parallel timeout profile cni CLUSTER=gameplane-e2e
    # These tests skip themselves on a cluster with any other name.
    case "$bucket" in
    upgrade) CLUSTER=gameplane-upgrade ;;
    postgres-upgrade | postgres-ha) CLUSTER="gameplane-$bucket" ;;
    esac
    read -r parallel timeout profile cni <<<"$(spec "$bucket")"
    # Marks the kernel log, so denials can be matched to a bucket. Priority 2,
    # because the image keeps lower priorities off the serial console.
    echo "<2>grsec-bench: start $label" | sudo tee /dev/kmsg >/dev/null
    export GAMEPLANE_UPGRADE_FROM="" GAMEPLANE_UPGRADE_DB=""
    case "$bucket" in
    upgrade) GAMEPLANE_UPGRADE_FROM="$(ci_upgrade_from e2e-upgrade)" ;;
    postgres-upgrade) GAMEPLANE_UPGRADE_FROM="$(ci_upgrade_from e2e-postgres)" GAMEPLANE_UPGRADE_DB=postgres ;;
    esac
    if bring_up "$bucket" "$profile" "$cni" >"$log" 2>&1 &&
        go_test "$bucket" "$parallel" "$timeout" "$regex" >>"$log" 2>&1 &&
        post_check "$bucket" >>"$log" 2>&1; then
        # A run in which every test skipped proved nothing.
        if grep -q '^--- PASS' "$log"; then status=PASS; else status=SKIP; fi
    else
        kind export logs "$OUT/$label-cluster" --name "$CLUSTER" >/dev/null 2>&1 || true
        kubectl --context "kind-$CLUSTER" get pods,events -A >"$OUT/$label-cluster.txt" 2>&1 || true
    fi
    for c in $(kind get clusters 2>/dev/null); do kind delete cluster --name "$c" >/dev/null 2>&1 || true; done
    printf '%s\t%s\t%s\n' "$label" "$status" "$((SECONDS - start))" >>"$OUT/buckets.tsv"
    echo "$status  $label  $((SECONDS - start))s"
    [ "$status" != FAIL ]
}

# The release CI upgrades from, read from the job so the two never drift.
ci_upgrade_from() {
    awk -v job="  $1:" '$0 == job {on = 1; next} on && /^  [a-z]/ {exit} on && $1 == "GAMEPLANE_UPGRADE_FROM:" {print $2; exit}' .github/workflows/ci.yaml
}

echo "building the e2e images"
: >"$OUT/buckets.tsv"
if ! docker buildx bake -f containers/docker-bake.hcl --load e2e e2e-gameprobe >"$OUT/images.log" 2>&1; then
    tail -n 30 "$OUT/images.log"
    printf 'images\tFAIL\t0\n' >>"$OUT/buckets.tsv"
    touch "$OUT/complete"
    exit 1
fi

rc=0
for b in "$@"; do
    case "$b" in
    # As in CI, each game test gets its own cluster.
    bot-fast | bot-heavy)
        for TEST in $(test/e2e/buckets.sh list "$b"); do run "$b-$TEST" "$b" "^$TEST\$" || rc=1; done
        TEST="" ;;
    *) run "$b" "$b" "$(test/e2e/buckets.sh regex "$b")" || rc=1 ;;
    esac
done
touch "$OUT/complete"
exit "$rc"
