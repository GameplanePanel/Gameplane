#!/usr/bin/env bash
# Install CSI volume snapshot support into the cluster the current kube context
# points at: the external-snapshotter CRDs and controller, the single-node
# hostpath CSI driver, a StorageClass and a VolumeSnapshotClass (both named
# below). kind's default local-path storage cannot take snapshots, so the
# volume-snapshot backup tests need this. Test clusters only: the driver keeps
# volume data on one node's filesystem and runs privileged.
#
# Usage:
#   deploy/kind/csi-snapshots.sh          # CTX=<context> picks another cluster

set -euo pipefail

# csi-driver-host-path v1.19.0 ships its Kubernetes 1.36 deployment (kind's
# node version here) as a link to deploy/kubernetes-1.35; its manifest names the
# sidecar versions below. Bump the tags, commits and checksums together.
SNAPSHOTTER_VERSION="v8.7.0"
SNAPSHOTTER_COMMIT="9cc6050ab00a0c56d84ba0279e518a00367363e7"
HOSTPATH_COMMIT="6fab18ae4fc4f486193b618114eeb817d9929242" # v1.19.0
PROVISIONER_COMMIT="72f13ee46fb93c11a72ef91549e70158283c03af" # v6.4.0
ATTACHER_COMMIT="40d44ae14961a415348180a0e666651e82e44eb7" # v4.13.0
RESIZER_COMMIT="baa08e6d8773f167dbddce36579f36d84bbe3fde" # v2.3.0

STORAGE_CLASS="csi-hostpath-sc"
SNAPSHOT_CLASS="csi-hostpath-snapclass"
DRIVER="hostpath.csi.k8s.io"

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing: $1" >&2; exit 1; }; }
need kubectl
need curl
need sha256sum

context="${CTX:-$(command kubectl config current-context)}"
kubectl() { command kubectl --context "$context" "$@"; }
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT

# fetch <name> <repository> <commit> <path> <sha256>
fetch() {
    # Retry transient upstream failures without relaxing the pinned checksum.
    curl --fail --silent --show-error --location \
        --connect-timeout 10 --max-time 30 --retry 5 --retry-max-time 120 \
        "https://raw.githubusercontent.com/kubernetes-csi/$2/$3/$4" \
        -o "$scratch/$1"
    echo "$5  $scratch/$1" | sha256sum --check
}

fetch snapshot.storage.k8s.io_volumesnapshotclasses.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    client/config/crd/snapshot.storage.k8s.io_volumesnapshotclasses.yaml \
    75e6565aac2c0f2949ed13ea884bbaa388cb7be576b558b709cf1168e011828d
fetch snapshot.storage.k8s.io_volumesnapshotcontents.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    client/config/crd/snapshot.storage.k8s.io_volumesnapshotcontents.yaml \
    895a3c1e73b60f06a0deb566dd123d01bdf1b2efc5d5ff5231ff8bbcf42dafc7
fetch snapshot.storage.k8s.io_volumesnapshots.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    client/config/crd/snapshot.storage.k8s.io_volumesnapshots.yaml \
    b032116e987fb1d7d93cec7d942833adeb9d95c9bdc7e00c10b280c2fe4a6c33
fetch groupsnapshot.storage.k8s.io_volumegroupsnapshotclasses.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    client/config/crd/groupsnapshot.storage.k8s.io_volumegroupsnapshotclasses.yaml \
    0ac1b24c628e73fbe3352c21c7929707453252a64072184727a82d2f3c42fc51
fetch groupsnapshot.storage.k8s.io_volumegroupsnapshotcontents.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    client/config/crd/groupsnapshot.storage.k8s.io_volumegroupsnapshotcontents.yaml \
    dc148b9798e4aa080ab3e2dc0681e029ef75ca31adfdf96cf0a14ec309ea9c79
fetch groupsnapshot.storage.k8s.io_volumegroupsnapshots.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    client/config/crd/groupsnapshot.storage.k8s.io_volumegroupsnapshots.yaml \
    59abaccbe9e85a611848489da53d855db4ab606894b0c4cab109a574b4a95b10
fetch controller-rbac.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    deploy/kubernetes/snapshot-controller/rbac-snapshot-controller.yaml \
    99c4ac480b6c9563be0d85599e29cc7b68b25a82d250b0e789726727551e8d38
fetch controller.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    deploy/kubernetes/snapshot-controller/setup-snapshot-controller.yaml \
    54b9342a7433c377b83a671babf416660078a716ec2e63f658a77aa629de5581
fetch sidecar-rbac-snapshotter.yaml external-snapshotter "${SNAPSHOTTER_COMMIT}" \
    deploy/kubernetes/csi-snapshotter/rbac-csi-snapshotter.yaml \
    de67f66412f17fab9868494f657fed4319d4c13777b921045afc04100bdc9c98
fetch sidecar-rbac-provisioner.yaml external-provisioner "${PROVISIONER_COMMIT}" \
    deploy/kubernetes/rbac.yaml \
    0ee8427b746a1d3b695705b74c2d7fb165121110b1a10c0b6e204918d93e814f
fetch sidecar-rbac-attacher.yaml external-attacher "${ATTACHER_COMMIT}" \
    deploy/kubernetes/rbac.yaml \
    3a38b5198b0496927c0ce26c63e71d43e2263e2dbbb93a83acdec71d7c90a766
fetch sidecar-rbac-resizer.yaml external-resizer "${RESIZER_COMMIT}" \
    deploy/kubernetes/rbac.yaml \
    3615af0d007d51e02e53cd6f7415ff7b418c3a21d33bb6ce506639223619cd82
fetch driverinfo.yaml csi-driver-host-path "${HOSTPATH_COMMIT}" \
    deploy/kubernetes-1.35/hostpath/csi-hostpath-driverinfo.yaml \
    464307265464b77189bd4b339774cd2de69589458a62a740028b248f248c7e9a
fetch plugin.yaml csi-driver-host-path "${HOSTPATH_COMMIT}" \
    deploy/kubernetes-1.35/hostpath/csi-hostpath-plugin.yaml \
    c3d075ee1dd17fa2b93d0ea216cd94d47b57f1f825210d0ca101607c58f9fdfa

echo "installing external-snapshotter ${SNAPSHOTTER_VERSION}"
for crd in "$scratch"/*snapshot.storage.k8s.io_*.yaml; do
    kubectl apply --server-side -f "$crd"
done
kubectl wait --for=condition=Established --timeout=120s \
    crd/volumesnapshots.snapshot.storage.k8s.io \
    crd/volumesnapshotcontents.snapshot.storage.k8s.io \
    crd/volumesnapshotclasses.snapshot.storage.k8s.io
# The release's manifest still names the previous controller image, and one
# replica is enough on a test cluster.
sed -e "s|\(sig-storage/snapshot-controller:\)v[0-9.]*|\1${SNAPSHOTTER_VERSION}|" \
    -e 's/^  replicas: 2$/  replicas: 1/' \
    "$scratch/controller.yaml" > "$scratch/controller-pinned.yaml"
kubectl apply -f "$scratch/controller-rbac.yaml" -f "$scratch/controller-pinned.yaml"
kubectl rollout status -n kube-system deployment/snapshot-controller --timeout=240s

echo "installing csi-driver-host-path"
# The upstream manifests expect the default namespace.
for manifest in "$scratch"/sidecar-rbac-*.yaml "$scratch/driverinfo.yaml" "$scratch/plugin.yaml"; do
    kubectl apply -n default -f "$manifest"
done
kubectl rollout status -n default statefulset/csi-hostpathplugin --timeout=300s

kubectl apply -f - <<YAML
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata:
  name: ${STORAGE_CLASS}
provisioner: ${DRIVER}
reclaimPolicy: Delete
volumeBindingMode: Immediate
allowVolumeExpansion: true
---
apiVersion: snapshot.storage.k8s.io/v1
kind: VolumeSnapshotClass
metadata:
  name: ${SNAPSHOT_CLASS}
driver: ${DRIVER}
deletionPolicy: Delete
YAML

# Provisioning fails until the kubelet has registered the driver.
for attempt in $(seq 1 60); do
    registered="$(kubectl get csinodes -o jsonpath='{.items[*].spec.drivers[*].name}')"
    if grep -qw "${DRIVER}" <<<"${registered}"; then
        echo "✓ CSI snapshots ready: StorageClass ${STORAGE_CLASS}, VolumeSnapshotClass ${SNAPSHOT_CLASS}"
        exit 0
    fi
    echo "  waiting for the kubelet to register ${DRIVER} (attempt ${attempt}/60)"
    sleep 2
done
echo "${DRIVER} never registered on a node" >&2
kubectl get pods -n default -o wide >&2 || true
exit 1
