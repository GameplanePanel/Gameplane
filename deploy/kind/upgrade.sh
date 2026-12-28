#!/usr/bin/env bash
# Ephemeral kind cluster seeded with the LAST PUBLISHED RELEASE, for the
# upgrade e2e test.
#
# Why this exists separately from e2e.sh: that script installs the
# working-tree chart with locally-built gameplane-test/* images, which is the
# right thing for every other bucket and exactly the wrong thing here. The
# upgrade test has to start from the artifacts a real user actually installed
# — the published chart, pulling the published GHCR images — and then upgrade
# to the working tree. So this script only does the "install the old release"
# half; the test itself runs `helm upgrade` to the working-tree chart.
#
# Usage:
#   deploy/kind/upgrade.sh up   [cluster-name] [tag]
#   deploy/kind/upgrade.sh install <existing-kind-cluster> [tag]
#   deploy/kind/upgrade.sh down [cluster-name]
#
# GAMEPLANE_UPGRADE_DB=postgres installs the old release on the PostgreSQL
# fixture (deploy/kind/postgres.yaml) instead of its default SQLite database.
#
# GAMEPLANE_UPGRADE_ADDONS=1 also loads the working-tree images of the add-on
# charts and of the installer that moves the optional features to them.

set -euo pipefail

ACTION="${1:-up}"
CLUSTER="${2:-gameplane-upgrade}"
TAG="${3:-${GAMEPLANE_E2E_TAG:-e2e}}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "${HERE}/../.." && pwd)"

# The release to upgrade FROM. Bump this at release time to the previous
# published version.
#
# Deliberately an explicit constant rather than "resolve the newest published
# chart": a regression test that silently changes what it tests is not a
# regression test.
#
# 0.6.5 is the last published release — its chart and operator/api/agent
# images exist on GHCR — so this is the genuine upgrade path that users take
# to the next release.
FROM_VERSION="${GAMEPLANE_UPGRADE_FROM:-0.6.5}"
# Releases from v0.4.0 on are published under the GameplanePanel org on GHCR;
# v0.3.0 and older stay under the original ghcr.io/valgulnecron owner.
case "$FROM_VERSION" in
0.[0-3].*) FROM_REGISTRY="ghcr.io/valgulnecron" ;;
*) FROM_REGISTRY="ghcr.io/gameplanepanel" ;;
esac
CHART_REF="oci://$FROM_REGISTRY/charts/gameplane"
# Releases up to v0.5.0 were signed with the key retired in December 2026.
case "$FROM_VERSION" in
0.[0-5].*) FROM_KEY="signing/2026-12-03-cosign-legacy.pub" ;;
*) FROM_KEY="signing/cosign.pub" ;;
esac

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing: $1" >&2; exit 1; }; }

case "${ACTION}" in
up|install)
    need kind
    need kubectl
    need helm
    need docker

    if [[ "$ACTION" == up ]]; then
        # Kind's default is a single control-plane node. Creation rejects
        # collisions and leaves the existing cluster and its volumes alone.
        kind create cluster --name "${CLUSTER}" --wait 90s
    elif [[ -z ${2:-} ]]; then
        echo "install requires the name of the existing Kind cluster" >&2
        exit 2
    fi

    kubectl cluster-info --context "kind-${CLUSTER}" >/dev/null

    # Load the NEW (working-tree) images now, so the upgrade the test performs
    # later needs no network. The OLD release's images are pulled from GHCR by
    # the install below — that is the point of the test.
    if [[ -z "${GAMEPLANE_PUBLISHED_CHART:-}" ]]; then
        images=(operator api agent sentinel)
        if [[ ${GAMEPLANE_UPGRADE_ADDONS:-} == 1 ]]; then
            images+=(telemetry-receiver mcp-server sftp audit-syslog-bridge capture-sidecar dns-hub dns-manager addon-installer)
        fi
        echo "loading working-tree gameplane-test images into kind: ${images[*]} (tag ${TAG})"
        for img in "${images[@]}"; do
            if ! docker image inspect "gameplane-test/${img}:${TAG}" >/dev/null 2>&1; then
                case "$img" in
                dns-hub|dns-manager) dockerfile="${REPO}/dns/Dockerfile.${img#dns-}" ;;
                addon-installer) dockerfile="${REPO}/operator/Dockerfile.addon-installer" ;;
                *) dockerfile="${REPO}/${img}/Dockerfile" ;;
                esac
                echo "  missing local image gameplane-test/${img}:${TAG} — building"
                # Component images build from a submodule (hack/submodules.sh).
                "${REPO}/hack/submodules.sh" ensure "$(basename "$(dirname "$dockerfile")")"
                docker build -t "gameplane-test/${img}:${TAG}" -f "$dockerfile" "${REPO}"
            fi
            kind load docker-image "gameplane-test/${img}:${TAG}" --name "${CLUSTER}"
        done
    fi

    chart_args=(--version "$FROM_VERSION")
    if [[ -n ${GAMEPLANE_PUBLISHED_CHART:-} ]]; then
        # Resolve the documented predecessor in its original registry. Record
        # what should be running before the seeded game and database migrate.
        source "$HERE/release-consumer-lib.sh"
        git -C "$REPO" fetch --quiet --no-tags --depth=1 origin "refs/tags/v$FROM_VERSION"
        previous_commit=$(git -C "$REPO" rev-parse --verify 'FETCH_HEAD^{commit}')
        repository=${CHART_REF#oci://}
        digest=$(oras resolve "$repository:$FROM_VERSION")
        verify_release_signature "$repository" "$digest" "$FROM_KEY"
        CHART_REF="$CHART_REF@$digest"
        chart_args=()
        metadata=$(helm show chart "$CHART_REF")
        [[ $(yq -r '.version' <<< "$metadata") == "$FROM_VERSION" &&
           $(yq -r '.appVersion' <<< "$metadata") == "$FROM_VERSION" ]]
        printf '\nPrevious chart `%s@%s`, version `%s`, Git commit `%s`\n' \
            "$repository" "$digest" "$FROM_VERSION" "$previous_commit" >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
        for component in api operator agent; do
            verify_release_image "$FROM_REGISTRY/gameplane/$component" "$FROM_VERSION" "$previous_commit" "$GAMEPLANE_PREVIOUS_RELEASE_DIGESTS" "$FROM_KEY"
        done
    fi
    db_args=()
    case "${GAMEPLANE_UPGRADE_DB:-sqlite}" in
    sqlite) ;;
    postgres)
        kubectl create namespace gameplane-system --dry-run=client -o yaml |
            kubectl --context "kind-${CLUSTER}" apply -f -
        kubectl --context "kind-${CLUSTER}" apply -f "${HERE}/postgres.yaml"
        kubectl --context "kind-${CLUSTER}" --namespace gameplane-system rollout status \
            statefulset/gameplane-postgres --timeout=180s
        db_args=(--set api.db.driver=postgres --set api.db.existingSecret=gameplane-postgres)
        ;;
    *)
        echo "unknown GAMEPLANE_UPGRADE_DB '${GAMEPLANE_UPGRADE_DB}' (want sqlite or postgres)" >&2
        exit 2
        ;;
    esac
    echo "installing PUBLISHED chart ${CHART_REF}, version ${FROM_VERSION}"
    # Value overrides mirror e2e.sh's, and are all about the harness rather
    # than the version under test:
    #   - api memory 1Gi: argon2id uses ~64Mi per hash and the 256Mi default
    #     OOM-kills the container under the suite's login rate (see e2e.sh).
    #   - defaultModuleSource off: it points at a public OCI registry the
    #     cluster can't reach, so --wait would block until timeout.
    #   - web off: the suite drives the API directly; beta.5 published no web
    #     image at all, so leaving it on would fail the install outright.
    #   - ingress off: nothing here goes through an ingress controller.
    #   - podSecurity.enforceRestricted off: the seeded busybox game runs as
    #     root, as in every other e2e install (e2e.sh, and the upgrade step in
    #     upgrade_e2e_test.go). Releases from v0.4.0 on default it to true.
    # Note what is NOT overridden: image.registry/image.tag. The old release
    # must pull its own published GHCR images, or this tests nothing.
    helm install gameplane "${CHART_REF}" \
        --kube-context "kind-${CLUSTER}" \
        "${chart_args[@]}" \
        --namespace gameplane-system --create-namespace \
        --set "ingress.enabled=false" \
        --set "web.enabled=false" \
        --set "podSecurity.enforceRestricted=false" \
        --set "api.resources.limits.memory=1Gi" \
        --set "operator.leaderElect=false" \
        --set "defaultModuleSource.enabled=false" \
        "${db_args[@]}" \
        --wait --timeout 6m

    echo
    echo "✓ cluster ${CLUSTER} running Gameplane ${FROM_VERSION} (published artifacts)"
    echo "  the upgrade test will helm-upgrade this to the working-tree chart"
    ;;

down)
    if ! kind get clusters | grep -qx "${CLUSTER}"; then
        echo "cluster ${CLUSTER} not found — nothing to do"
        exit 0
    fi
    kind delete cluster --name "${CLUSTER}"
    ;;

*)
    echo "usage: $0 {up|install|down} [cluster-name] [tag]" >&2
    exit 2
    ;;
esac
