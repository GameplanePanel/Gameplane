#!/usr/bin/env bash
# Run e2e tests on a kind cluster, or on a cluster that already exists.
#
# Usage:
#   run.sh join [games]   every game join test, one after another unless JOIN_JOBS
#                         is set. `games` is "all" (default) or a list such as
#                         "terraria,factorio"
#   run.sh bucket <name>  one bucket of buckets.sh, on a cluster that is up
#   run.sh suite          every bucket that works on a named cluster (named
#                         clusters only; for kind use `make test-e2e`)
#
# The cluster is the kind cluster GAMEPLANE_E2E_CLUSTER (default
# gameplane-e2e), or the disposable one named by REMOTE_KUBECONFIG and
# REMOTE_CONTEXT; see deploy/kind/target.sh. `join` and `suite` install the
# test Gameplane when it is missing and leave it there; `make e2e-down` removes
# it.
#
# Settings (environment):
#   GAMEPLANE_E2E_TAG   tag of the local test images (default e2e)
#   JOIN_QUERY=1        `join` also runs the games that only have a query test
#   JOIN_JOBS           games that `join` runs at the same time (default 1; more
#                       needs bash 4.3 or later)
#   JOIN_TIMEOUT        longest time for one game (default 100m)
#   JOIN_OUT            where `join` keeps the logs (default tmp/join-tests)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "${HERE}/../.." && pwd)"
CLUSTER="${GAMEPLANE_E2E_CLUSTER:-gameplane-e2e}"
TAG="${GAMEPLANE_E2E_TAG:-e2e}"
# shellcheck source=deploy/kind/target.sh
. "${REPO}/deploy/kind/target.sh"
trap target_close EXIT

# The buckets that need nothing but the default install. The others stop
# machines, start from a published release, need a second cluster or need
# containers on kind's Docker network.
REMOTE_BUCKETS="operator api-auth api-roles api-rbac api-agent api-mods bot-fast telemetry optional-components backup-archives recovery standalone sftp themes dns ratelimit"
# In those buckets, the tests that only pass on kind: the address pools are
# fixed to kind's Docker network, and two drills check for a kind context.
REMOTE_SKIP='^(TestAddressPool_.*|TestGameServer_RestoredRolloutRehearsal|TestColdWakeFleet_ConcurrentJoins)$'

usage() { sed -n '2,27p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//' >&2; exit 2; }

installed() { helm status gameplane --namespace "${TARGET_SYSTEM_NS}" >/dev/null 2>&1; }

# up opens the target, after installing the test Gameplane when it is missing.
up() {
    target_need go docker kubectl helm
    if target_is_remote; then
        target_open ""
        if target_owned && installed; then return 0; fi
        target_close
    else
        target_need kind
        if kind get clusters 2>/dev/null | grep -qx "${CLUSTER}"; then
            target_open "${CLUSTER}"
            installed || {
                echo "kind cluster ${CLUSTER} has no Gameplane: remove it with make e2e-down" >&2
                return 1
            }
            return 0
        fi
    fi
    # The caller's kubeconfig again: e2e.sh opens the target by itself.
    KUBECONFIG="${CALLER_KUBECONFIG}" make -C "${REPO}" e2e-images KIND_E2E_TAG="${TAG}"
    KUBECONFIG="${CALLER_KUBECONFIG}" "${REPO}/deploy/kind/e2e.sh" up "${CLUSTER}" "${TAG}"
    target_open "${CLUSTER}"
}

# open_installed opens a target that must be up already.
open_installed() {
    target_open "${CLUSTER}"
    if target_is_remote && ! target_owned; then
        echo "the test Gameplane is not installed on ${KUBE_CONTEXT}: run make e2e-up first" >&2
        return 1
    fi
}

suite_env() {
    export GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_TAG="${TAG}"
    export GAMEPLANE_E2E_CLUSTER="${CLUSTER}" GAMEPLANE_E2E_CONTEXT="${KUBE_CONTEXT}"
}

bucket() {
    local regex skip=()
    regex="$("${HERE}/buckets.sh" regex "$1")"
    if target_is_remote; then
        case " ${REMOTE_BUCKETS} bot-heavy capture-overhead " in
        *" $1 "*) ;;
        *)
            echo "bucket $1 only runs on kind. On a named cluster: ${REMOTE_BUCKETS} bot-heavy capture-overhead" >&2
            return 2
            ;;
        esac
        skip=(-skip "${REMOTE_SKIP}")
        echo "not on a named cluster, skipped: ${REMOTE_SKIP}"
    fi
    (cd "${HERE}" && go test -tags=e2e -count=1 -timeout 50m -v -run "${regex}" ${skip[@]+"${skip[@]}"} .)
}

suite() {
    target_is_remote || usage
    local name failed="" caller="${CALLER_KUBECONFIG}"
    up
    suite_env
    for name in ${REMOTE_BUCKETS}; do
        echo "=== bucket ${name}"
        # Some buckets change the release. Give each one the default install,
        # as in CI, and let the sign-in limiter refill (5 a minute, 10 at most).
        KUBECONFIG="${caller}" E2E_KEEP_IMAGES=1 "${REPO}/deploy/kind/e2e.sh" up "${CLUSTER}" "${TAG}"
        sleep 120
        bucket "${name}" || failed="${failed} ${name}"
    done
    [ -z "${failed}" ] || { echo "failed buckets:${failed}" >&2; return 1; }
    echo "every bucket passed"
}

# join_tests prints "<test> <game>" for every game join test.
join_tests() {
    awk -v query="${JOIN_QUERY:-}" '
        /^func Test/ { name = $2; sub(/\(.*/, "", name) }
        /skipUnlessGameInScope\(t, "/ && name ~ /^TestGameServer_.*Bot_(Joined|Query)$/ {
            if (name ~ /_Query$/ && query != "1") next
            split($0, part, "\""); print name, part[2]
        }' "${HERE}"/*_test.go | sort
}

# join_one <test> <game> <folder> runs one join test and notes its result.
join_one() {
    local name="$1" game="$2" out="$3" log="$3/$1.log" result
    # A process for each game, so one that hangs ends alone.
    (cd "${HERE}" && GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES="${game}" "${out}/e2e.test" \
        -test.v -test.timeout "${JOIN_TIMEOUT:-100m}" -test.run "^${name}\$") >"${log}" 2>&1 || true
    result="$(sed -nE "s/^--- (PASS|FAIL|SKIP): ${name} .*/\1/p" "${log}" | tail -n 1)"
    result="${result:-FAIL}" # no result line: the process died or ran out of time
    if [ "${result}" = FAIL ]; then tail -n 25 "${log}"; fi
    echo "${result}  ${game}  ${name}" | tee -a "${out}/summary.txt"
}

join() {
    local games="$1" out="${JOIN_OUT:-${REPO}/tmp/join-tests}" jobs="${JOIN_JOBS:-1}" picked name game failed
    [[ "${jobs}" =~ ^[1-9][0-9]*$ ]] || { echo "JOIN_JOBS must be a number from 1" >&2; return 2; }
    picked="$(join_tests)"
    if [ "${games}" != all ]; then
        for game in ${games//,/ }; do
            grep -q " ${game}\$" <<<"${picked}" || {
                echo "no join test for \"${game}\". Games: $(cut -d' ' -f2 <<<"${picked}" | sort -u | paste -sd' ' -)" >&2
                return 2
            }
        done
        picked="$(while read -r name game; do
            case ",${games// /}," in *",${game},"*) echo "${name} ${game}" ;; esac
        done <<<"${picked}")"
    fi
    # The join client runs as a Pod in the cluster and is in no registry.
    docker build -t "gameplane-test/gameprobe:${TAG}" -f "${HERE}/Dockerfile" "${REPO}"
    up
    suite_env
    mkdir -p "${out}"
    rm -f "${out}"/*.log "${out}/summary.txt"
    (cd "${HERE}" && go test -c -tags=e2e -o "${out}/e2e.test" .)
    while read -r name game <&3; do
        # Game files can fill a node, which then drops images that no Pod uses.
        target_load "gameplane-test/agent:${TAG}" "gameplane-test/gameprobe:${TAG}"
        echo "=== ${name} (${out}/${name}.log)"
        if [ "${jobs}" -gt 1 ]; then
            join_one "${name}" "${game}" "${out}" 3<&- &
            while [ "$(jobs -pr | wc -l)" -ge "${jobs}" ]; do wait -n || true; done
            continue
        fi
        join_one "${name}" "${game}" "${out}"
        # Free this game's files before the next one downloads its own.
        kubectl wait --for=delete pvc --all --namespace gameplane-games --timeout=2m >/dev/null 2>&1 || true
    done 3<<<"${picked}"
    wait
    rm -f "${out}/e2e.test"
    printf '\n%s\n' "$(cat "${out}/summary.txt")"
    failed="$(grep -c '^FAIL' "${out}/summary.txt" || true)"
    echo "${failed} of $(wc -l <"${out}/summary.txt") failed. Logs: ${out}"
    [ "${failed}" = 0 ]
}

CALLER_KUBECONFIG="${KUBECONFIG:-}"
case "${1:-}" in
join) join "${2:-all}" ;;
bucket)
    [ -n "${2:-}" ] || usage
    target_need go kubectl helm
    open_installed
    suite_env
    bucket "$2"
    ;;
suite) suite ;;
*) usage ;;
esac
