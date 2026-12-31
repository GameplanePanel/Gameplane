#!/usr/bin/env bash
# Whole-cluster loss drill: builds a kind cluster, protects it the way
# docs/disaster-recovery.md says, deletes it, rebuilds from what was kept
# outside, and compares the restored world byte for byte.
#
# The protect and restore steps are not copied here: they are the code blocks
# marked `<!-- drill:... -->` in the runbook, so this drill fails when the
# runbook no longer works.
#
# Usage: deploy/kind/disaster-recovery-drill.sh        (or `make dr-drill`)
#
# It creates and deletes the kind clusters gameplane-dr-old and
# gameplane-dr-new and the container gameplane-dr-restic. It uses its own
# kubeconfig and never touches another cluster.
#
# Settings (environment):
#   DR_CHART          chart to install (default: this checkout's charts/gameplane)
#   DR_CHART_VERSION  version of an oci:// chart
#   DR_VALUES         extra Helm values file, for example to test local images
#   DR_KIND_CONFIG    kind cluster config file
#   DR_NODE_SETUP     command run with the cluster name after each cluster start
#   DR_DATA_MIB       size of the test world in MiB (default 256)
#   DR_REPORT         where to write the JSON report
#   DR_KEEP=1         keep the rebuilt cluster and the repository for inspection

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "${HERE}/../.." && pwd)"
RUNBOOK="${REPO}/docs/disaster-recovery.md"
CHART="${DR_CHART:-${REPO}/charts/gameplane}"
DATA_MIB="${DR_DATA_MIB:-256}"
OLD=gameplane-dr-old
NEW=gameplane-dr-new
RESTIC=gameplane-dr-restic
SYS=gameplane-system
GAMES=gameplane-games
SERVER=dr-world

for tool in docker kind kubectl helm jq curl openssl sha256sum cmp; do
    command -v "${tool}" >/dev/null 2>&1 || { echo "missing: ${tool}" >&2; exit 1; }
done

WORK="$(mktemp -d)"
OUTSIDE="${WORK}/outside" # everything that survives the cluster
mkdir "${OUTSIDE}"
export KUBECONFIG="${WORK}/kubeconfig"
REPORT="${DR_REPORT:-${PWD}/disaster-recovery-report.json}"
STAGE=setup
PASSED=false
LOST_AT=0
declare -A TIMES=()

log() { echo "[drill] $*"; }

# mark records the seconds since the cluster was lost.
mark() { TIMES[$1]=$(($(date +%s) - LOST_AT)); log "$1 at ${TIMES[$1]}s after the loss"; }

finish() {
    local key times="{}"
    for key in "${!TIMES[@]}"; do
        times="$(jq --arg k "${key}" --argjson v "${TIMES[$key]}" '.[$k] = $v' <<<"${times}")"
    done
    jq -n --argjson passed "${PASSED}" --arg stage "${STAGE}" --argjson mib "${DATA_MIB}" \
        --argjson times "${times}" \
        '{drill: "cluster-loss", passed: $passed, stage: $stage, dataMiB: $mib, secondsAfterLoss: $times}' \
        >"${REPORT}"
    log "report: ${REPORT}"
    if [ "${DR_KEEP:-}" = 1 ]; then
        log "kept: cluster ${NEW}, container ${RESTIC}, files ${WORK}"
        return
    fi
    kind delete cluster --name "${OLD}" >/dev/null 2>&1 || true
    kind delete cluster --name "${NEW}" >/dev/null 2>&1 || true
    docker rm -fv "${RESTIC}" >/dev/null 2>&1 || true
    rm -rf "${WORK}"
}

# runbook prints the code block that follows the marker `<!-- drill:NAME -->`.
runbook() {
    local block
    block="$(awk -v marker="<!-- drill:$1 -->" '
        index($0, marker) { found = 1; next }
        found && !open && /^ *```sh/ { open = 1; indent = match($0, /[^ ]/) - 1; next }
        open && /^ *```$/ { exit }
        open { print substr($0, indent + 1) }' "${RUNBOOK}")"
    [ -n "${block}" ] || { echo "no runbook block named $1" >&2; return 1; }
    printf '%s\n' "${block}"
}

# run_block runs a runbook block from the folder that survives the cluster.
run_block() { log "runbook: $1"; (cd "${OUTSIDE}" && runbook "$1" | bash -euo pipefail); }

cluster_up() {
    local args=(--name "$1" --wait 120s)
    [ -z "${DR_KIND_CONFIG:-}" ] || args+=(--config "${DR_KIND_CONFIG}")
    kind create cluster "${args[@]}"
    [ -z "${DR_NODE_SETUP:-}" ] || ${DR_NODE_SETUP} "$1"
}

install_panel() {
    local args=(--namespace "${SYS}" --create-namespace -f "${OUTSIDE}/values.yaml" --timeout 5m)
    # A WaitForFirstConsumer claim needs the copy Pod while the API is held at zero.
    if [[ " $* " != *" api.accessMaintenance=true "* ]]; then args+=(--wait); fi
    [ -z "${DR_CHART_VERSION:-}" ] || args+=(--version "${DR_CHART_VERSION}")
    [ -z "${DR_VALUES:-}" ] || args+=(-f "${DR_VALUES}")
    helm upgrade --install gameplane "${CHART}" "${args[@]}" "$@" >/dev/null
}

inspect_panel() { # dry-run, checkpoint or verify-recovery
    local overrides image
    case "$1" in
      dry-run|checkpoint|verify-recovery) ;;
      *) return 2 ;;
    esac
    # Copy only the settings needed to inspect the fenced API's SQLite volume.
    overrides=$(kubectl -n "${SYS}" get deployment gameplane-api -o json | jq -ce --arg op "$1" '
      select(.spec.replicas == 0 and .metadata.annotations["gameplane.local/access-reset-protocol"] == "pending")
      | .spec.template.spec
      | select(.serviceAccountName == "gameplane-api")
      | (.containers[] | select(.name == "api")) as $api
      | select([$api.env[] | select(.name == "GAMEPLANE_DB_DRIVER") | .value] == ["sqlite"])
      | [.volumes[] | select(.name == "data" and .persistentVolumeClaim)] as $data
      | [$api.volumeMounts[] | select(.name == "data" and .mountPath == "/data")] as $mounts
      | select(($data | length) == 1 and ($mounts | length) == 1)
      | {spec: {
          serviceAccountName, securityContext, restartPolicy: "Never", volumes: $data,
          containers: [($api | {
            name: "panel-inspect", image, imagePullPolicy, securityContext, stdin: true, stdinOnce: true,
            command: (["/api", "access-reset", $op, "--local-admin=drill"] + [.args[]? | select(. == "--remote-clusters=false")]),
            env: [.env[] | select(.name | IN("GAMEPLANE_NAMESPACE", "GAMEPLANE_CREDENTIALS_NAMESPACE",
              "GAMEPLANE_EXTRA_NAMESPACES", "GAMEPLANE_DB_DRIVER", "GAMEPLANE_DB_DSN"))],
            volumeMounts: $mounts
          })]
        }}
      | if $op == "verify-recovery" then
          .spec.volumes += [{name: "evidence", secret: {secretName: "panel-dr-evidence",
            items: [{key: "checkpoint.json", path: "checkpoint.json"}]}}]
          | .spec.containers[0].volumeMounts += [{name: "evidence", mountPath: "/evidence", readOnly: true}]
          | .spec.containers[0].command += ["--checkpoint-file=/evidence/checkpoint.json"]
        else . end
    ') || return 1
    image=$(jq -er '.spec.containers[0].image' <<<"${overrides}") || return 1
    printf '%s' "${PASSWORD}" | kubectl -n "${SYS}" run panel-inspect -i --rm --quiet --pod-running-timeout=300s --restart=Never \
      --image="${image}" --override-type=merge --overrides="${overrides}" | jq -ce .
}

hold_panel() {
    install_panel --set api.accessMaintenance=true --set-string api.accessResetCheckpoint= "$@"
    run_block check-fence
}

verify_panel() {
    kubectl -n "${SYS}" create secret generic panel-dr-evidence --from-file="checkpoint.json=$1" >/dev/null
    inspect_panel verify-recovery >"${WORK}/verified.json"
    kubectl -n "${SYS}" delete secret panel-dr-evidence >/dev/null
    cmp "$1" "${WORK}/verified.json"
}

# The only account is the synthetic local admin. This drill has never issued a
# session or assigned a server. Check the live UIDs separately from the dump.
inspect_inventory() {
    inspect_panel dry-run | jq -e --arg server "${SERVER}" --arg ns "${GAMES}" \
        --arg registration "$(kubectl get ns kube-system -o jsonpath='{.metadata.uid}')" \
        --arg namespace "$(kubectl get ns "${GAMES}" -o jsonpath='{.metadata.uid}')" \
        --arg uid "$(kubectl -n "${GAMES}" get gameserver "${SERVER}" -o jsonpath='{.metadata.uid}')" '
            select((.people | length) == 1 and .people[0].username == "drill"
                and .people[0].primaryRole == "admin" and .people[0].hasPrimaryBinding
                and (.scopes | length) == 1 and (.items | length) == 0)
            | .scopes[0] as $s
            | select($s.cluster == "local" and $s.namespace == $ns and $s.unknown == false
                and $s.registrationUid == $registration and $s.namespaceUid == $namespace
                and ($s.servers | length) == 1 and $s.servers[0].name == $server
                and $s.servers[0].uid == $uid and $s.servers[0].ownerId == null
                and $s.servers[0].collaborators == null)
            | {auditId, auditHash, people, scopes}'
}

wait_phase() { # kind, name, phase
    local phase="" attempt
    for attempt in $(seq 300); do
        phase="$(kubectl -n "${GAMES}" get "$1" "$2" -o jsonpath='{.status.phase}')"
        [ "${phase}" != "$3" ] || return 0
        [ "$1:${phase}" != "backup:Failed" ] && [ "$1:${phase}" != "restore:Failed" ] || break
        sleep 1
    done
    echo "$1/$2 is '${phase}' after ${attempt} checks, want $3" >&2
    kubectl -n "${GAMES}" get "$1" "$2" -o jsonpath='{.status}' >&2
    return 1
}

# world_sums prints a checksum of every world file on both volumes.
world_sums() {
    kubectl -n "${GAMES}" exec "${SERVER}-0" -c game -- \
        sh -c 'find /data /saves -type f ! -name heartbeat -exec sha256sum {} + | sort -k2'
}

login_works() {
    local pid port code
    kubectl -n "${SYS}" port-forward svc/gameplane-api :443 >"${WORK}/forward.log" 2>&1 &
    pid=$!
    for _ in $(seq 20); do
        port="$(sed -n 's/^Forwarding from 127.0.0.1:\([0-9]*\).*/\1/p' "${WORK}/forward.log")"
        [ -z "${port}" ] || break
        sleep 1
    done
    # Read again each time: the drill replaces the install.
    kubectl -n "${SYS}" get configmap gameplane-ca-bundle -o jsonpath='{.data.ca\.crt}' >"${WORK}/panel-ca.crt"
    code="$(jq -n --arg p "${PASSWORD}" '{username: "drill", password: $p}' |
        curl -s --cacert "${WORK}/panel-ca.crt" -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
            --data-binary @- "https://localhost:${port}/auth/login" || true)"
    kill "${pid}"
    [ "${code}" = 200 ] || { echo "login answered ${code}, want 200" >&2; return 1; }
}

template() {
    kubectl apply -f - <<'EOF'
apiVersion: gameplane.local/v1alpha1
kind: GameTemplate
metadata:
  name: dr-world
spec:
  displayName: Disaster recovery drill
  game: drill
  version: "1"
  image: busybox:1.38.0
  command: ["sh", "-c", "while true; do date +%s > /data/heartbeat; sleep 2; done"]
  security: { runAsUser: 1000, runAsGroup: 1000, fsGroup: 1000 }
  ports: [{ name: noop, containerPort: 12345, advertise: true, protocol: TCP }]
  storage:
    size: 2Gi
    mountPath: /data
    extra: [{ name: saves, mountPath: /saves, size: 1Gi, backupRole: data }]
EOF
}

for name in "${OLD}" "${NEW}"; do
    if kind get clusters 2>/dev/null | grep -qx "${name}"; then
        echo "kind cluster ${name} already exists; delete it first" >&2
        exit 1
    fi
done
if docker container inspect "${RESTIC}" >/dev/null 2>&1; then
    echo "container ${RESTIC} already exists; delete it first" >&2
    exit 1
fi
trap finish EXIT

PASSWORD="$(openssl rand -hex 16)"
cat >"${OUTSIDE}/values.yaml" <<'EOF'
ingress: { enabled: false }
web: { enabled: false }
defaultModuleSource: { enabled: false }
api: { telemetry: { enabled: false }, db: { driver: sqlite } }
# The drill's repository is a plain HTTP server on port 8000. The chart opens
# only 443 and 22 for backups.
networkPolicies:
  backupEgress:
    ports:
      - { protocol: TCP, port: 443 }
      - { protocol: TCP, port: 22 }
      - { protocol: TCP, port: 8000 }
EOF

STAGE=build
log "building the cluster that will be lost"
cluster_up "${OLD}"
docker run -d --name "${RESTIC}" --network kind restic/rest-server:0.14.0 \
    rest-server --listen :8000 --no-auth --path /data >/dev/null
install_panel
printf '%s' "${PASSWORD}" | kubectl -n "${SYS}" exec -i deploy/gameplane-api -- \
    /api bootstrap-admin --username drill --password-stdin
restic_ip="$(docker inspect "${RESTIC}" -f '{{.NetworkSettings.Networks.kind.IPAddress}}')"
kubectl -n "${GAMES}" create secret generic dr-repo \
    --from-literal=repo="rest:http://${restic_ip}:8000/" \
    --from-literal=password="$(openssl rand -hex 16)"
kubectl -n gameplane-system-credentials create secret generic dr-dashboard-credential \
    --from-literal=token=kept
template
kubectl apply -f - <<EOF
apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata: { name: ${SERVER}, namespace: ${GAMES} }
spec: { templateRef: { name: dr-world } }
---
apiVersion: gameplane.local/v1alpha1
kind: BackupSchedule
metadata: { name: dr-nightly, namespace: ${GAMES} }
spec:
  serverRef: { name: ${SERVER} }
  repoRef: { name: dr-repo, key: repo }
  schedule: "0 3 1 1 *"
  volumePolicy: all-data
  quiesce: false
EOF
wait_phase gameserver "${SERVER}" Running
kubectl -n "${GAMES}" exec "${SERVER}-0" -c game -- sh -c "
    mkdir -p /data/region /data/players
    for i in \$(seq $((DATA_MIB / 8))); do dd if=/dev/urandom of=/data/region/\$i bs=1M count=8 2>/dev/null; done
    for i in \$(seq 500); do echo \"player \$i\" > /data/players/\$i; done
    dd if=/dev/urandom of=/saves/slot1 bs=1M count=16 2>/dev/null
    sync"
world_sums >"${WORK}/before.sha256"

STAGE=protect
kubectl apply -f - <<EOF
apiVersion: gameplane.local/v1alpha1
kind: Backup
metadata: { name: dr-backup, namespace: ${GAMES} }
spec:
  serverRef: { name: ${SERVER} }
  repoRef: { name: dr-repo, key: repo }
  strategy: restic-snapshot
  volumePolicy: all-data
  quiesce: false
EOF
wait_phase backup dr-backup Succeeded
kubectl -n "${SYS}" scale deployment/gameplane-api --replicas=0
hold_panel
run_block export-secrets
run_block export-objects
inspect_inventory >"${OUTSIDE}/original.json"
inspect_panel checkpoint >"${OUTSIDE}/checkpoint.json"
export PANEL_CLAIM=gameplane-api-data
run_block copy-pod
run_block backup-panel
read -r PANEL_SHA256 PANEL_ARCHIVE < "${OUTSIDE}"/panel-data-*.tar.sha256
export PANEL_SHA256 PANEL_ARCHIVE
verify_panel "${OUTSIDE}/checkpoint.json"

STAGE=replace-volume
original_uid=$(kubectl -n "${SYS}" get pvc "${PANEL_CLAIM}" -o jsonpath='{.metadata.uid}')
run_block recovery-claim
export PANEL_CLAIM=gameplane-api-recovery
hold_panel --set-string "api.storage.existingClaim=${PANEL_CLAIM}"
test "$(kubectl -n "${SYS}" get pvc gameplane-api-data -o jsonpath='{.metadata.uid}')" = "${original_uid}"
run_block copy-pod
if PANEL_SHA256=invalid run_block restore-panel; then
    echo "restore accepted a mismatched archive digest" >&2
    exit 1
fi
run_block restore-panel
verify_panel "${OUTSIDE}/checkpoint.json"

STAGE=lose
log "deleting the whole cluster"
LOST_AT="$(date +%s)"
kind delete cluster --name "${OLD}"

STAGE=rebuild
cluster_up "${NEW}"
mark clusterReady
hold_panel
mark panelInstalled
run_block restore-secrets
export PANEL_CLAIM=gameplane-api-data
run_block copy-pod
run_block restore-panel
mark panelDatabaseRestored
template
run_block restore-objects
run_block restore-backups
# The verified archive is unchanged. The portable export creates new
# registration, namespace and server identities, so reject the old proof.
inspect_inventory >"${WORK}/recovered.json"
jq -e --slurpfile old "${OUTSIDE}/original.json" '
    def stable: del(.scopes[0].registrationUid, .scopes[0].namespaceUid, .scopes[0].servers[0].uid);
    .scopes[0].registrationUid != $old[0].scopes[0].registrationUid and
    .scopes[0].namespaceUid != $old[0].scopes[0].namespaceUid and
    .scopes[0].servers[0].uid != $old[0].scopes[0].servers[0].uid and
    (stable == ($old[0] | stable))' "${WORK}/recovered.json" >/dev/null
kubectl -n "${SYS}" create secret generic panel-dr-evidence --from-file="checkpoint.json=${OUTSIDE}/checkpoint.json"
if inspect_panel verify-recovery >"${WORK}/unexpected.json" 2>"${WORK}/mismatch.log"; then
    echo "old checkpoint accepted on a replacement cluster" >&2
    exit 1
fi
grep -q 'recovered access or audit position differs' "${WORK}/mismatch.log"
kubectl -n "${SYS}" delete secret panel-dr-evidence
inspect_panel checkpoint >"${OUTSIDE}/replacement.json"
verify_panel "${OUTSIDE}/replacement.json"
policy=$(jq -er 'select(.version == 2) | .policy | select(test("^[0-9a-f]{64}$"))' "${WORK}/verified.json")
install_panel --set api.accessMaintenance=false --set-string "api.accessResetCheckpoint=${policy}"
kubectl -n "${SYS}" rollout status deployment/gameplane-api --timeout=120s
login_works
mark panelServing

STAGE=restore-world
kubectl apply -f - <<EOF
apiVersion: gameplane.local/v1alpha1
kind: Restore
metadata: { name: dr-restore, namespace: ${GAMES} }
spec:
  backupRef: { name: dr-backup }
  serverRef: { name: ${SERVER} }
EOF
wait_phase restore dr-restore Succeeded
mark worldRestored
kubectl -n "${GAMES}" patch gameserver "${SERVER}" --type merge -p '{"spec":{"suspend":false}}'
wait_phase gameserver "${SERVER}" Running
mark serverRunning

STAGE=verify
world_sums >"${WORK}/after.sha256"
diff "${WORK}/before.sha256" "${WORK}/after.sha256"
kept="$(kubectl -n gameplane-system-credentials get secret dr-dashboard-credential -o jsonpath='{.data.token}' | base64 -d)"
[ "${kept}" = kept ] || { echo "dashboard credential not restored" >&2; exit 1; }
suspended="$(kubectl -n "${GAMES}" get backupschedule dr-nightly -o jsonpath='{.spec.suspend}')"
[ "${suspended}" = true ] || { echo "schedule was not kept paused" >&2; exit 1; }
STAGE=done
PASSED=true
log "passed: $(wc -l <"${WORK}/after.sha256") files identical, server running ${TIMES[serverRunning]}s after the loss"
