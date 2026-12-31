#!/usr/bin/env bash
# Cluster for end-to-end tests: an ephemeral kind cluster, or an existing one.
#
# Usage:
#   deploy/kind/e2e.sh up    [cluster-name] [tag] [profile]
#   deploy/kind/e2e.sh down  [cluster-name]
#
# With REMOTE_KUBECONFIG and REMOTE_CONTEXT set (deploy/kind/target.sh), `up`
# installs the same thing on that existing cluster and `down` removes it
# again. The cluster must be disposable and must not have a Gameplane of its
# own. Only the default profile works there, and without the MetalLB address
# pools, whose ranges come from kind's Docker network.
# E2E_KEEP_IMAGES=1 does not load the images again.
#
# Diffs from dev-up (deploy/kind/up.sh):
#   - Single-node by default; two-node adds one worker for Hostport handoff,
#     and management adds two workers for scheduling and disruption checks.
#   - Skips ingress-nginx (the dashboard isn't exercised here).
#   - Loads pre-built gameplane-test/{operator,api,agent,sentinel,capture-sidecar,telemetry-receiver,fakeoidc}:<tag>
#     images (and gameplane-test/gameprobe:<tag> when present).
#   - Helm install with --wait so pods are Ready before tests start.
#
# Image tag defaults to "e2e". Override via the second argument or
# the GAMEPLANE_E2E_TAG env var.
#
# Profile defaults to "default". The "postgres" profile (spec 013 US5) runs
# the standard API image against deploy/kind/postgres.yaml using the DSN
# referenced by the gameplane-postgres Secret. The "bundled-db" profile
# (spec 055) has three workers, installs CloudNativePG through cnpg.sh and lets
# the chart create the panel database. Every other profile names SQLite, so it
# stays on SQLite whatever the chart's default is.

set -euo pipefail

ACTION="${1:-up}"
CLUSTER="${2:-gameplane-e2e}"
TAG="${3:-${GAMEPLANE_E2E_TAG:-e2e}}"
PROFILE="${4:-default}"
CNI="${GAMEPLANE_E2E_CNI:-kindnet}"
case "${CNI}" in
kindnet | cilium) ;;
*) echo "unsupported E2E CNI: ${CNI}" >&2; exit 2 ;;
esac
case "${PROFILE}" in
default | postgres | postgres-ha | two-node | management | bundled-db) ;;
*)
    echo "unknown profile '${PROFILE}' (want default, postgres, postgres-ha, two-node, management or bundled-db)" >&2
    exit 2
    ;;
esac
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "${HERE}/../.." && pwd)"
CHART_DIR="${REPO}/charts/gameplane"

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing: $1" >&2; exit 1; }; }

# shellcheck source=deploy/kind/target.sh
. "${HERE}/target.sh"
ADDRESS_MANAGER=metallb
if target_is_remote; then
    ADDRESS_MANAGER=none
    if [ "${PROFILE}" != default ] || [ "${CNI}" != kindnet ]; then
        echo "profile ${PROFILE} with ${CNI} needs a kind cluster: unset REMOTE_KUBECONFIG and REMOTE_CONTEXT" >&2
        exit 2
    fi
fi

# load_image <image> puts a local image on every node.
load_image() {
    if target_is_remote; then
        [ "${E2E_KEEP_IMAGES:-}" = 1 ] || target_load "$1"
    else
        kind load docker-image "$1" --name "${CLUSTER}"
    fi
}

# kind ships no LoadBalancer implementation, so without MetalLB every
# LoadBalancer Service sits at <pending> forever and the address-pool tests
# would assert against nothing.
# shellcheck source=deploy/kind/metallb.sh
. "${HERE}/metallb.sh"

# The two test pools the Track B e2e coverage assigns from. Their ranges MUST
# be carved from the kind docker bridge subnet: an address outside it is
# unroutable from the nodes, so MetalLB would hand out addresses nothing can
# reach and every pool assertion would pass on a dead endpoint. The prefix is
# read back from docker rather than hardcoded, because the bridge subnet is
# docker's choice (commonly 172.18.0.0/16) and not guaranteed.
apply_metallb_pools() {
    local subnet prefix range_east range_west range_single attempt
    subnet="$(docker network inspect kind \
        -f '{{range .IPAM.Config}}{{.Subnet}} {{end}}' | tr ' ' '\n' | grep -m1 '\.' || true)"
    case "${subnet}" in
    */16) ;;
    *)
        echo "unexpected kind bridge subnet '${subnet}' (want an IPv4 /16) — cannot carve address pools" >&2
        return 1
        ;;
    esac
    prefix="$(echo "${subnet}" | cut -d. -f1,2)"
    range_east="${prefix}.255.100-${prefix}.255.110"
    range_west="${prefix}.255.200-${prefix}.255.210"
    range_single="${prefix}.255.150-${prefix}.255.150"

    echo "defining MetalLB pools pool-us-east (${range_east}), pool-us-west (${range_west}) and pool-e2e-single (${range_single})"
    # IPAddressPool and L2Advertisement are gated by MetalLB's validating
    # webhook, which keeps refusing connections for a few seconds after the
    # controller Deployment reports Available. Retry instead of racing it.
    for attempt in 1 2 3 4 5 6 7 8 9 10; do
        if kubectl apply -f - <<EOF
apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata:
  name: pool-us-east
  namespace: metallb-system
spec:
  addresses:
    - ${range_east}
---
# pool-us-west never auto-assigns: only a Service that explicitly names it
# draws from it, so "the address came from pool-us-west" is proof the
# operator's pool translation ran, not an accident of allocation order.
apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata:
  name: pool-us-west
  namespace: metallb-system
spec:
  autoAssign: false
  addresses:
    - ${range_west}
---
# pool-e2e-single holds exactly one address and never auto-assigns. It exists
# only so TestAddressPool_PoolExhausted can exhaust a pool without starving the
# parallel tests that draw from pool-us-east and pool-us-west. Do not reference
# it from any other test.
apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata:
  name: pool-e2e-single
  namespace: metallb-system
spec:
  autoAssign: false
  addresses:
    - ${range_single}
---
apiVersion: metallb.io/v1beta1
kind: L2Advertisement
metadata:
  name: pool-us-east
  namespace: metallb-system
spec:
  ipAddressPools:
    - pool-us-east
---
apiVersion: metallb.io/v1beta1
kind: L2Advertisement
metadata:
  name: pool-us-west
  namespace: metallb-system
spec:
  ipAddressPools:
    - pool-us-west
---
apiVersion: metallb.io/v1beta1
kind: L2Advertisement
metadata:
  name: pool-e2e-single
  namespace: metallb-system
spec:
  ipAddressPools:
    - pool-e2e-single
EOF
        then
            return 0
        fi
        echo "  pool apply failed (attempt ${attempt}/10) — waiting for the MetalLB webhook"
        sleep 5
    done
    echo "MetalLB pools never applied — webhook did not come up" >&2
    return 1
}

create_kind_cluster() {
    # Start from a clean cluster every time. The self-hosted CI runner is
    # persistent, so a cancelled run can leave a zombie cluster behind: kind
    # still lists it, but its kubeconfig context is gone (kubectl then falls
    # back to localhost:8080 and everything fails) and a leftover Helm release
    # would break the reinstall. Delete any same-named cluster before creating.
    # Local fast-iteration reuses the cluster via `make test-e2e-keep`, which
    # does not call this `up` path.
    if kind get clusters | grep -qx "${CLUSTER}"; then
        echo "removing pre-existing cluster ${CLUSTER} for a clean slate"
        kind delete cluster --name "${CLUSTER}" || true
    fi
    echo "creating kind cluster ${CLUSTER} (${PROFILE}, ${CNI})"
    kind_networking=""
    kind_wait=90s
    if [ "${CNI}" = cilium ]; then
        kind_networking=$'networking:\n  disableDefaultCNI: true'
        kind_wait=0s # Nodes become Ready after Cilium is installed below.
    fi
    extra_nodes=""
    if [[ "${PROFILE}" == "two-node" ]]; then
        extra_nodes="  - role: worker"
    elif [[ "${PROFILE}" == "management" || "${PROFILE}" == "postgres-ha" ]]; then
        extra_nodes=$'  - role: worker\n  - role: worker'
    elif [[ "${PROFILE}" == "bundled-db" ]]; then
        # One worker per copy of the database, so a test can stop one.
        extra_nodes=$'  - role: worker\n  - role: worker\n  - role: worker'
    fi
    kind create cluster --name "${CLUSTER}" --wait "${kind_wait}" --config - <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
${kind_networking}
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry]
      config_path = "/etc/containerd/certs.d"
nodes:
  - role: control-plane
${extra_nodes}
EOF

    kubectl cluster-info --context "kind-${CLUSTER}" >/dev/null

    # Pull Docker Hub images through Google's public mirror first. The nodes
    # pull anonymously, so a busy runner address hits Docker Hub's rate limit
    # (429) and the game or init container never starts. containerd falls
    # back to Docker Hub itself for anything the mirror does not hold.
    for node in $(kind get nodes --name "${CLUSTER}"); do
        docker exec "${node}" mkdir -p /etc/containerd/certs.d/docker.io
        cat <<EOF | docker exec -i "${node}" tee /etc/containerd/certs.d/docker.io/hosts.toml >/dev/null
server = "https://registry-1.docker.io"

[host."https://mirror.gcr.io"]
  capabilities = ["pull", "resolve"]
EOF
    done

    if [ "${CNI}" = cilium ]; then
        # Pin the enforcing CNI; kindnet does not implement NetworkPolicy.
        # Keep policyCIDRMatchMode at its default, as most installs do: node
        # addresses then match no CIDR rule, so agents and sentinels reach the
        # API server only through the chart's CiliumNetworkPolicies.
        # https://docs.cilium.io/en/stable/installation/kind/
        helm upgrade --install cilium cilium --repo https://helm.cilium.io/ \
            --version 1.20.3 --namespace kube-system \
            --set image.pullPolicy=IfNotPresent --set ipam.mode=kubernetes \
            --set operator.replicas=1 --wait --timeout 5m
        kubectl wait nodes --all --for=condition=Ready --timeout=120s
    fi

    install_metallb
    apply_metallb_pools
}

case "${ACTION}" in
up)
    need kubectl
    need helm
    need docker
    if target_is_remote; then
        need jq
        trap target_close EXIT
        target_open ""
        target_claim
    else
        need kind
        create_kind_cluster
    fi

    echo "loading gameplane-test/{operator,api,agent,sentinel,capture-sidecar,telemetry-receiver,mcp-server,sftp,audit-syslog-bridge,tunnel-frp,dns-hub,dns-manager,addon-installer}:${TAG} images"
    for img in operator api agent sentinel capture-sidecar telemetry-receiver mcp-server sftp audit-syslog-bridge tunnel-frp dns-hub dns-manager addon-installer; do
        if ! docker image inspect "gameplane-test/${img}:${TAG}" >/dev/null 2>&1; then
            echo "  missing local image gameplane-test/${img}:${TAG} — building"
            dockerfile="${REPO}/${img}/Dockerfile"
            case "${img}" in
            tunnel-frp) dockerfile="${REPO}/tunnel/Dockerfile.frp" ;;
            # The DNS layer (spec 046): two images from the dns submodule.
            dns-hub) dockerfile="${REPO}/dns/Dockerfile.hub" ;;
            dns-manager) dockerfile="${REPO}/dns/Dockerfile.manager" ;;
            addon-installer) dockerfile="${REPO}/operator/Dockerfile.addon-installer" ;;
            esac
            # Component images build from a submodule (hack/submodules.sh).
            "${REPO}/hack/submodules.sh" ensure "$(basename "$(dirname "${dockerfile}")")"
            docker build -t "gameplane-test/${img}:${TAG}" -f "${dockerfile}" "${REPO}"
        fi
        load_image "gameplane-test/${img}:${TAG}"
    done

    # The game-bot probe runs the protocol bot inside the cluster. Only the
    # game-bot job builds it, so load it when it happens to be present rather
    # than forcing every other bucket to build it.
    if docker image inspect "gameplane-test/gameprobe:${TAG}" >/dev/null 2>&1; then
        echo "loading gameplane-test/gameprobe:${TAG}"
        load_image "gameplane-test/gameprobe:${TAG}"
    fi

    # The fake OIDC issuer (test/e2e/internal/fakeoidc) backs the
    # Helm-seeded OIDC role-mapping e2e tests (T049). Every bucket's
    # cluster gets it — its Dockerfile lives outside the per-component
    # <name>/Dockerfile convention, so it isn't covered by the loop above.
    echo "loading gameplane-test/fakeoidc:${TAG}"
    if ! docker image inspect "gameplane-test/fakeoidc:${TAG}" >/dev/null 2>&1; then
        echo "  missing local image gameplane-test/fakeoidc:${TAG} — building"
        docker build -t "gameplane-test/fakeoidc:${TAG}" -f "${REPO}/test/e2e/Dockerfile.fakeoidc" "${REPO}"
    fi
    load_image "gameplane-test/fakeoidc:${TAG}"

    # Create a second StorageClass for e2e install-time-default testing.
    # This must be created before the Helm install so the operator can find
    # it when materializing PVCs.
    echo "creating gameplane-e2e-install-default StorageClass"
    if target_is_remote; then
        target_storage_class gameplane-e2e-install-default
        target_storage_class standard # kind's default class; some tests name it
    else
        kubectl apply -f - <<'EOF'
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata:
  name: gameplane-e2e-install-default
provisioner: rancher.io/local-path
# volumeBindingMode must be WaitForFirstConsumer because the rancher.io/local-path
# provisioner cannot bind immediately — it needs to know which node the consuming pod
# landed on before it can provision. Omitting this field causes every PVC to hang at
# Pending indefinitely.
volumeBindingMode: WaitForFirstConsumer
reclaimPolicy: Delete
EOF
    fi

    # Stand up the fake OIDC issuer and its Secret *before* the one Helm
    # install below: the API process performs OIDC discovery against
    # --oidc-issuer synchronously at startup (api/cmd/main.go), once,
    # never retried — if the issuer isn't already reachable the "helm"
    # provider silently never comes into existence for the pod's whole
    # lifetime (see api/internal/auth/registry.go's Registry.legacy).
    # gameplane-system must pre-exist since Helm's --create-namespace
    # only runs during the install call further down.
    echo "creating gameplane-system namespace (pre-Helm, for the fake-OIDC fixture)"
    kubectl create namespace gameplane-system --dry-run=client -o yaml | kubectl apply -f -

    if [[ "${PROFILE}" == postgres || "${PROFILE}" == postgres-ha ]]; then
        echo "deploying PostgreSQL (postgres profile)"
        kubectl apply -f "${HERE}/postgres.yaml"
        kubectl rollout status --namespace gameplane-system \
            statefulset/gameplane-postgres --timeout=180s
        ready=""
        for attempt in $(seq 1 60); do
            if kubectl exec --namespace gameplane-system gameplane-postgres-0 -- \
                pg_isready -U gameplane -d gameplane >/dev/null 2>&1; then
                ready=1
                break
            fi
            echo "  waiting for pg_isready (attempt ${attempt}/60)"
            sleep 2
        done
        if [ -z "${ready}" ]; then
            echo "PostgreSQL never became ready" >&2
            exit 1
        fi
    fi

    # Plain http is refused for URLs that carry credentials, so the in-cluster
    # fixtures the API dials (fake OIDC issuer, notification sink, the
    # telemetry test receivers, *.gameplane-system.svc) serve https
    # with a throwaway CA. The API trusts it through api.trustedCA; e2e tests
    # read the same ConfigMap (test/e2e/fixture_tls_e2e_test.go).
    echo "creating e2e fixture CA, TLS Secret and trusted-CA ConfigMap"
    FIXTURE_TLS_DIR="$(mktemp -d)"
    openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=gameplane-e2e-fixture-ca \
        -keyout "${FIXTURE_TLS_DIR}/ca.key" -out "${FIXTURE_TLS_DIR}/ca.crt" 2>/dev/null
    openssl req -newkey rsa:2048 -nodes -subj /CN=gameplane-e2e-fixture \
        -keyout "${FIXTURE_TLS_DIR}/tls.key" -out "${FIXTURE_TLS_DIR}/tls.csr" 2>/dev/null
    printf '%s\n' \
        "subjectAltName=DNS:gameplane-test-fakeoidc.gameplane-system.svc.cluster.local,DNS:e2e-notify-sink.gameplane-system.svc.cluster.local,DNS:*.gameplane-system.svc,DNS:localhost,IP:127.0.0.1" \
        "extendedKeyUsage=serverAuth" > "${FIXTURE_TLS_DIR}/ext.cnf"
    openssl x509 -req -in "${FIXTURE_TLS_DIR}/tls.csr" -CA "${FIXTURE_TLS_DIR}/ca.crt" \
        -CAkey "${FIXTURE_TLS_DIR}/ca.key" -CAcreateserial -days 30 \
        -extfile "${FIXTURE_TLS_DIR}/ext.cnf" -out "${FIXTURE_TLS_DIR}/tls.crt" 2>/dev/null
    kubectl create secret tls gameplane-e2e-fixture-tls --namespace gameplane-system \
        --cert="${FIXTURE_TLS_DIR}/tls.crt" --key="${FIXTURE_TLS_DIR}/tls.key" \
        --dry-run=client -o yaml | kubectl apply -f -
    kubectl create configmap gameplane-e2e-trusted-ca --namespace gameplane-system \
        --from-file=ca.crt="${FIXTURE_TLS_DIR}/ca.crt" --dry-run=client -o yaml | kubectl apply -f -
    rm -rf "${FIXTURE_TLS_DIR}"

    echo "creating gameplane-oidc client-secret Secret"
    kubectl create secret generic gameplane-oidc \
        --namespace gameplane-system \
        --from-literal=clientSecret=e2e-test-oidc-client-secret \
        --dry-run=client -o yaml | kubectl apply -f -

    echo "deploying gameplane-test-fakeoidc fixture"
    kubectl apply -f - <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: gameplane-test-fakeoidc
  namespace: gameplane-system
  labels:
    app.kubernetes.io/name: gameplane-test-fakeoidc
    app.kubernetes.io/component: e2e-fixture
spec:
  replicas: 1
  selector:
    matchLabels: { app.kubernetes.io/name: gameplane-test-fakeoidc }
  template:
    metadata:
      labels: { app.kubernetes.io/name: gameplane-test-fakeoidc }
    spec:
      securityContext:
        runAsNonRoot: true
        seccompProfile: { type: RuntimeDefault }
      containers:
        - name: fakeoidc
          image: gameplane-test/fakeoidc:${TAG}
          imagePullPolicy: Never
          securityContext:
            allowPrivilegeEscalation: false
            capabilities: { drop: [ALL] }
          resources:
            requests: { cpu: 10m, memory: 16Mi }
            limits: { cpu: 200m, memory: 64Mi }
          ports:
            - { name: https, containerPort: 8080 }
          env:
            - { name: ISSUER, value: "https://gameplane-test-fakeoidc.gameplane-system.svc.cluster.local:8080" }
            - { name: CLIENT_ID, value: "gameplane-e2e-helm-oidc" }
            - { name: REDIRECT_URI, value: "https://gameplane.e2e.invalid/auth/oidc/helm/callback" }
            - { name: TLS_CERT_FILE, value: /tls/tls.crt }
            - { name: TLS_KEY_FILE, value: /tls/tls.key }
          volumeMounts:
            - { name: tls, mountPath: /tls, readOnly: true }
          readinessProbe:
            httpGet: { path: /.well-known/openid-configuration, port: https, scheme: HTTPS }
            initialDelaySeconds: 1
      volumes:
        - name: tls
          secret: { secretName: gameplane-e2e-fixture-tls }
---
apiVersion: v1
kind: Service
metadata:
  name: gameplane-test-fakeoidc
  namespace: gameplane-system
  labels:
    app.kubernetes.io/name: gameplane-test-fakeoidc
    app.kubernetes.io/component: e2e-fixture
spec:
  selector: { app.kubernetes.io/name: gameplane-test-fakeoidc }
  ports:
    - { name: https, port: 8080, targetPort: https }
EOF
    kubectl rollout status --namespace gameplane-system \
        deployment/gameplane-test-fakeoidc --timeout=120s

    DB_SETS=(--set api.db.driver=sqlite)
    NETWORK_SETS=()
    if [ "${CNI}" = cilium ]; then
        # Single-node IPv4 fixture: use actual endpoint/source addresses.
        node_ip="$(kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')"
        api_ip="$(kubectl get endpoints kubernetes -n default -o jsonpath='{.subsets[0].addresses[0].ip}')"
        NETWORK_SETS=(--set networkPolicies.strict=true
            --set-string "networkPolicies.kubeletCIDRs[0]=${node_ip}/32"
            --set-string "networkPolicies.apiServerCIDRs[0]=${api_ip}/32"
            --set networkPolicies.probePorts[0].protocol=TCP
            --set networkPolicies.probePorts[0].port=25566)
    fi
    if [[ "${PROFILE}" == postgres || "${PROFILE}" == postgres-ha ]]; then
        DB_SETS=(--set api.db.driver=postgres --set api.db.existingSecret=gameplane-postgres)
    fi
    HELM_TIMEOUT=5m
    if [[ "${PROFILE}" == bundled-db ]]; then
        # The previous CloudNativePG version: the bucket's drills then also
        # prove the oldest supported one, and one of them upgrades it.
        "${HERE}/cnpg.sh" install "$("${HERE}/cnpg.sh" previous-chart)"
        DB_SETS=(--set api.db.driver=postgres)
        # The API is ready only after the nodes pulled the PostgreSQL image
        # and the first copy of the database started.
        HELM_TIMEOUT=10m
    fi
    if [[ "${PROFILE}" == postgres-ha ]]; then
        kubectl label nodes "${CLUSTER}-worker" "${CLUSTER}-worker2" gameplane-ha=worker
        DB_SETS+=(--set-string api.nodeSelector.gameplane-ha=worker)
    fi

    echo "helm upgrade --install gameplane"
    # Bump the API container's memory limit above the chart default of
    # 256Mi. The bootstrap-admin subcommand and every login endpoint
    # invocation runs argon2id, which uses ~64Mi of working memory per
    # hash; the default limit OOM-kills the container under e2e's
    # frequent BootstrapAdmin/APIClient calls. The suite runs with
    # t.Parallel(), so several logins (64Mi each) can hash at once —
    # 1Gi keeps ~4 concurrent hashes plus baseline comfortably clear.
    # Disable the default upstream ModuleSource: it points at a public OCI
    # registry the e2e cluster can't reach, so `--wait` would block on it
    # (kstatus reports the never-indexed source as InProgress) until timeout.
    # The module e2e tests provision their own in-cluster registry + source.
    # Disable the web front end: the suite drives the API directly via
    # port-forward (never the browser), so building/loading the nginx image
    # would only add minutes, and `--wait` would block on an unloaded image.
    # The legacy fixtures exercise Hostport, in-pod capture and root init.
    # The restricted-workloads bucket upgrades this same installation to PSA.
    # The port pool serves TestGameServer_PortPool* (port_pool_e2e_test.go).
    helm upgrade --install gameplane "${CHART_DIR}" \
        --namespace gameplane-system --create-namespace \
        --set-string "image.registry=gameplane-test" \
        --set-string "image.tag=${TAG}" \
        --set "ingress.enabled=false" \
        --set "web.enabled=false" \
        --set "operator.agentImage=gameplane-test/agent:${TAG}" \
        --set "operator.sentinelImage=gameplane-test/sentinel:${TAG}" \
        --set "podSecurity.enforceRestricted=false" \
        --set "capture.enabled=true" \
        --set "capture.image=gameplane-test/capture-sidecar:${TAG}" \
        --set "api.resources.limits.memory=1Gi" \
        --set "api.oidc.enabled=true" \
        --set "api.oidc.issuer=https://gameplane-test-fakeoidc.gameplane-system.svc.cluster.local:8080" \
        --set "api.trustedCA.configMapName=gameplane-e2e-trusted-ca" \
        --set "api.oidc.clientID=gameplane-e2e-helm-oidc" \
        --set "api.oidc.redirectURL=https://gameplane.e2e.invalid/auth/oidc/helm/callback" \
        --set "api.oidc.roleMappings.admin[0]=gameplane-e2e-oidc-admins" \
        --set "operator.leaderElect=false" \
        --set "operator.addressManager=${ADDRESS_MANAGER}" \
        --set "operator.portPools[0].name=e2e-pool" \
        --set "operator.portPools[0].ports=31000-31005" \
        --set "operator.portPools[0].templates[0]=e2e-portpool-a" \
        --set "operator.portPools[0].templates[1]=e2e-portpool-b" \
        --set "operator.portPools[1].name=e2e-pool-serving" \
        --set "operator.portPools[1].ports=31010-31012" \
        --set "operator.portPools[1].templates[0]=e2e-portpool-c" \
        --set "operator.gameDataStorage.storageClassName=gameplane-e2e-install-default" \
        --set "defaultModuleSource.enabled=false" \
        ${DB_SETS[@]+"${DB_SETS[@]}"} \
        ${NETWORK_SETS[@]+"${NETWORK_SETS[@]}"} \
        --wait --timeout "${HELM_TIMEOUT}"

    # Add-on charts (spec 058), from the working tree. The telemetry receiver
    # is always installed, so no report of a CI install reaches the project's
    # provider (spec 022 R17); GAMEPLANE_E2E_ADDONS names any others.
    read -r -a ADDONS <<< "telemetry-receiver ${GAMEPLANE_E2E_ADDONS:-}"
    "${HERE}/../../hack/install-addons.sh" "${ADDONS[@]}" -- \
        --set-string "image.registry=gameplane-test" --set-string "image.tag=${TAG}"

    echo
    echo "✓ cluster ${KUBE_CONTEXT:-${CLUSTER}} ready (image tag ${TAG}, profile ${PROFILE})"
    echo "  GAMEPLANE_E2E_REUSE_CLUSTER=1 reuses this cluster across go test runs"
    ;;

down)
    if target_is_remote; then
        trap target_close EXIT
        target_open ""
        target_uninstall
        exit 0
    fi
    if ! kind get clusters | grep -qx "${CLUSTER}"; then
        echo "cluster ${CLUSTER} not found — nothing to do"
        exit 0
    fi
    kind delete cluster --name "${CLUSTER}"
    ;;

*)
    echo "usage: $0 up|down [cluster-name] [tag] [profile]" >&2
    exit 2
    ;;
esac
