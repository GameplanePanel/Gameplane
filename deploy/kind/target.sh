#!/usr/bin/env bash
# Which cluster the test scripts act on. Source it, do not run it.
#
# By default that is a kind cluster the script creates. To use a cluster that
# already exists, name it with both of these:
#
#   REMOTE_KUBECONFIG   path of its kubeconfig file
#   REMOTE_CONTEXT      name of its context in that file
#
# There is no default and the current context is never used: these scripts
# replace, stop and delete things, so the cluster must be a disposable one that
# someone named on purpose. The scripts then work with a private copy of the
# kubeconfig that holds only that context, so nothing they start can reach
# another cluster.

TARGET_LABEL=gameplane.local/test-install
TARGET_SYSTEM_NS=gameplane-system
TARGET_LOADER_NS=gameplane-test-images
TARGET_TMP=""

target_is_remote() { [ -n "${REMOTE_KUBECONFIG:-}${REMOTE_CONTEXT:-}" ]; }

target_need() {
    local tool
    for tool in "$@"; do
        command -v "${tool}" >/dev/null 2>&1 || { echo "missing: ${tool}" >&2; return 1; }
    done
}

# target_close removes the private kubeconfig and the image loader. Call it
# from the script's EXIT trap.
target_close() {
    [ -n "${TARGET_TMP}" ] || return 0
    if [ -e "${TARGET_TMP}/loader" ]; then
        kubectl delete namespace "${TARGET_LOADER_NS}" --wait=false >/dev/null 2>&1 || true
    fi
    rm -rf "${TARGET_TMP}"
    TARGET_TMP=""
}

# target_open <kind-cluster> points kubectl and helm at the target and sets
# KUBE_CONTEXT. The kind cluster must exist already.
target_open() {
    target_need kubectl || return 1
    TARGET_TMP="$(mktemp -d)"
    local pinned="${TARGET_TMP}/kubeconfig"
    (umask 077 && : >"${pinned}")
    if target_is_remote; then
        if [ -z "${REMOTE_KUBECONFIG:-}" ] || [ -z "${REMOTE_CONTEXT:-}" ]; then
            echo "name the cluster with both REMOTE_KUBECONFIG and REMOTE_CONTEXT" >&2
            return 2
        fi
        [ -f "${REMOTE_KUBECONFIG}" ] || { echo "no such kubeconfig: ${REMOTE_KUBECONFIG}" >&2; return 2; }
        kubectl --kubeconfig "${REMOTE_KUBECONFIG}" --context "${REMOTE_CONTEXT}" \
            config view --raw --minify --flatten >"${pinned}" || return 1
        KUBE_CONTEXT="${REMOTE_CONTEXT}"
    else
        kind get kubeconfig --name "$1" >"${pinned}" || return 1
        KUBE_CONTEXT="kind-$1"
    fi
    # Settings of the caller's shell that would pick another cluster.
    unset HELM_KUBECONTEXT HELM_KUBEAPISERVER HELM_KUBETOKEN HELM_NAMESPACE
    export KUBECONFIG="${pinned}" KUBE_CONTEXT
    kubectl --request-timeout=15s get namespace kube-system >/dev/null || {
        echo "cannot reach cluster ${KUBE_CONTEXT}" >&2
        return 1
    }
    echo "using cluster ${KUBE_CONTEXT} at $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')"
}

target_owned() {
    [ "$(kubectl get namespace "${TARGET_SYSTEM_NS}" --ignore-not-found \
        -o "jsonpath={.metadata.labels['gameplane\.local/test-install']}")" = true ]
}

# target_claim refuses a cluster with a Gameplane that these scripts did not
# install, and otherwise marks the namespace they install into as theirs.
target_claim() {
    local owned=0 existing servers=""
    target_owned && owned=1
    if [ "${owned}" = 0 ]; then
        existing="$(kubectl get namespace "${TARGET_SYSTEM_NS}" --ignore-not-found -o name)" || return 1
        if [ -z "${existing}" ] && [ -n "$(kubectl get crd gameservers.gameplane.local --ignore-not-found -o name)" ]; then
            servers="$(kubectl get gameservers.gameplane.local --all-namespaces -o name)" || return 1
        fi
        if [ -n "${existing}${servers}" ]; then
            cat >&2 <<MSG
Cluster ${KUBE_CONTEXT} already has a Gameplane that the test scripts did not
install. They would replace it and later delete it with all its game servers,
so nothing was changed. Use a cluster without Gameplane. If this one is
disposable, uninstall Gameplane and delete its namespaces first.
MSG
            return 1
        fi
        kubectl create namespace "${TARGET_SYSTEM_NS}" || return 1
    fi
    kubectl label namespace "${TARGET_SYSTEM_NS}" "${TARGET_LABEL}=true" --overwrite >/dev/null
}

# target_uninstall removes what the scripts installed on a named cluster,
# including every Gameplane object. It refuses an install that is not theirs.
target_uninstall() {
    target_need helm || return 1
    if ! target_owned; then
        echo "no Gameplane installed by the test scripts on ${KUBE_CONTEXT}, nothing removed" >&2
        return 1
    fi
    local kinds kind left=0
    kinds="$(kubectl get crd -o name | sed -n 's|^customresourcedefinition.apiextensions.k8s.io/\(.*\.gameplane\.local\)$|\1|p')"
    # The operator must still run here: it clears the finalizers.
    for kind in ${kinds}; do
        kubectl delete "${kind}" --all --all-namespaces --timeout=180s || left=1
    done
    if [ "${left}" = 1 ]; then
        echo "some Gameplane objects could not be deleted; fix that and run this again" >&2
        return 1
    fi
    # The add-on charts first: they read the main release's install record.
    local addon
    for addon in $(helm list --all --short --namespace "${TARGET_SYSTEM_NS}" --filter '^gameplane-'); do
        helm uninstall "${addon}" --namespace "${TARGET_SYSTEM_NS}" --wait --timeout 5m || return 1
    done
    if helm status gameplane --namespace "${TARGET_SYSTEM_NS}" >/dev/null 2>&1; then
        helm uninstall gameplane --namespace "${TARGET_SYSTEM_NS}" --wait --timeout 5m || return 1
    fi
    kubectl delete storageclass --selector "${TARGET_LABEL}=true" --ignore-not-found || return 1
    # The marked namespace goes last, so an interrupted removal can be repeated.
    kubectl delete namespace gameplane-games "${TARGET_SYSTEM_NS}-credentials" \
        --ignore-not-found --timeout=300s || return 1
    for kind in ${kinds}; do
        kubectl delete crd "${kind}" --ignore-not-found --timeout=60s || return 1
    done
    kubectl delete namespace "${TARGET_SYSTEM_NS}" --timeout=300s
}

# target_storage_class <name> creates a StorageClass that works like the
# cluster's default one. An existing class of that name is left alone.
target_storage_class() {
    [ -z "$(kubectl get storageclass "$1" --ignore-not-found -o name)" ] || return 0
    kubectl get storageclass -o json | jq -e --arg name "$1" --arg label "${TARGET_LABEL}" '
        [.items[] | select(.metadata.annotations["storageclass.kubernetes.io/is-default-class"] == "true")][0]
        // error("the cluster has no default StorageClass")
        | {apiVersion, kind, metadata: {name: $name, labels: {($label): "true"}},
           provisioner, parameters, mountOptions, volumeBindingMode, reclaimPolicy: "Delete"}' |
        kubectl create -f -
}

# target_loader starts one privileged Pod per node that hands images to the
# node's containerd. A named cluster then needs no registry.
target_loader() {
    [ ! -e "${TARGET_TMP}/loader" ] || return 0
    # A loader that an earlier run left behind is still being deleted.
    kubectl delete namespace "${TARGET_LOADER_NS}" --ignore-not-found --timeout=120s >/dev/null || return 1
    touch "${TARGET_TMP}/loader"
    kubectl create -f - <<YAML || return 1
apiVersion: v1
kind: Namespace
metadata:
  name: ${TARGET_LOADER_NS}
  labels:
    pod-security.kubernetes.io/enforce: privileged
---
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: loader
  namespace: ${TARGET_LOADER_NS}
spec:
  selector: { matchLabels: { app: loader } }
  template:
    metadata: { labels: { app: loader } }
    spec:
      hostPID: true
      automountServiceAccountToken: false
      terminationGracePeriodSeconds: 1
      tolerations: [{ operator: Exists }]
      affinity:
        nodeAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
            nodeSelectorTerms:
              - matchExpressions:
                  - { key: kubernetes.io/os, operator: In, values: [linux] }
                  - { key: type, operator: NotIn, values: [kwok] }
      containers:
        - name: loader
          image: busybox:1.36
          command: [sleep, infinity]
          securityContext: { privileged: true }
YAML
    kubectl rollout status --namespace "${TARGET_LOADER_NS}" daemonset/loader --timeout=180s
}

# target_archive <image> <file> saves an image for this machine's platform
# alone. Docker's containerd image store keeps the index of every platform but
# only this machine's layers, and such an archive does not import.
target_archive() {
    local platform
    platform="$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}')" || return 1
    docker save --platform "${platform}" -o "$2" "$1" 2>/dev/null || docker save -o "$2" "$1"
}

# target_load <image>... puts local Docker images on every node of the target.
target_load() {
    local image pod pods arch archive="${TARGET_TMP}/image.tar"
    if ! target_is_remote; then
        for image in "$@"; do
            target_archive "${image}" "${archive}" || return 1
            kind load image-archive "${archive}" --name "${KUBE_CONTEXT#kind-}" || return 1
            rm -f "${archive}"
        done
        return 0
    fi
    arch="$(docker version --format '{{.Server.Arch}}')" || return 1
    if kubectl get nodes -l 'type!=kwok' -o jsonpath='{range .items[*]}{.status.nodeInfo.architecture}{"\n"}{end}' | grep -qvx "${arch}"; then
        echo "the images are built for ${arch}, but ${KUBE_CONTEXT} has nodes of another architecture" >&2
        return 1
    fi
    target_loader || return 1
    pods="$(kubectl get pods --namespace "${TARGET_LOADER_NS}" -l app=loader -o name)" || return 1
    [ -n "${pods}" ] || { echo "no node of ${KUBE_CONTEXT} can take images" >&2; return 1; }
    for image in "$@"; do
        echo "loading ${image} into ${KUBE_CONTEXT}"
        target_archive "${image}" "${archive}" || return 1
        for pod in ${pods}; do
            # k3s and RKE2 bring their own containerd next to their own ctr.
            kubectl exec -i --namespace "${TARGET_LOADER_NS}" "${pod}" -- \
                nsenter -t 1 -m -- sh -c '
                    if command -v k3s >/dev/null 2>&1; then exec k3s ctr -n k8s.io images import -; fi
                    if [ -x /var/lib/rancher/rke2/bin/ctr ]; then
                        exec /var/lib/rancher/rke2/bin/ctr -a /run/k3s/containerd/containerd.sock -n k8s.io images import -
                    fi
                    command -v ctr >/dev/null 2>&1 || { echo "this node has no ctr command, cannot load images" >&2; exit 1; }
                    exec ctr -n k8s.io images import -' <"${archive}" >/dev/null || return 1
        done
        rm -f "${archive}"
    done
}
