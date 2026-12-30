#!/usr/bin/env bash
# Install the upstream core controller only on the disposable upgrade cluster.
set -euo pipefail
context="${CTX:?kind upgrade context required}"
[[ "$context" == "kind-${CLUSTER:?kind upgrade cluster required}" ]]
kubectl() { command kubectl --context "$context" "$@"; }
bundle="$(mktemp)"
trap 'rm -f "$bundle"' EXIT
# argoproj/argo-cd v3.6.1
curl --fail --location --silent --show-error --retry 4 --max-time 80 \
    https://raw.githubusercontent.com/argoproj/argo-cd/94037c4d4e1af4bd0651d37a179fbd9e347e668c/manifests/core-install.yaml \
    --output "$bundle"
echo "0b38189d6e1fd76ef5c3db10355026c48a02020d82bf21a1a1b5ab16dffe4f3c  $bundle" | sha256sum --check
kubectl create namespace argocd
kubectl apply --server-side --namespace argocd --filename "$bundle"
kubectl set env -n argocd deployment/argocd-repo-server --containers=argocd-repo-server ARGOCD_GIT_MODULES_ENABLED=false
# The controller gives the repo server 60s per manifest request by default.
# The first request clones this repository, which can take longer on a CI
# runner (DeadlineExceeded on the gameplane-crds source), so allow 180s. The
# controller reads the key at start, so restart it; the rollout wait below
# covers the restart.
kubectl patch configmap -n argocd argocd-cmd-params-cm --type merge \
    -p '{"data":{"controller.repo.server.timeout.seconds":"180"}}'
kubectl rollout restart -n argocd statefulset/argocd-application-controller
# Immediately after creation a CRD can report null conditions. Wait for
# the API to publish Established=True on both resources before discovery.
crds=(crd/applications.argoproj.io crd/appprojects.argoproj.io)
deadline=$((SECONDS + 120))
until kubectl get "${crds[@]}" --request-timeout=5s -o json |
    jq -e '.items | length == 2 and all(.[]; any(.status.conditions[]?; .type == "Established" and .status == "True"))' >/dev/null; do
    if ((SECONDS >= deadline)); then
        kubectl get "${crds[@]}" -o json | jq '.items[] | {name: .metadata.name, conditions: .status.conditions}' >&2
        exit 1
    fi
    sleep 1
done
# Argo CD can't sync without Redis. Its image comes from a different registry
# than the rest, and some runners can't pull from it even after minutes of
# kubelet retries. Fall back to the same image on Google's Docker Hub mirror,
# then on Docker Hub.
redis_image="$(kubectl get -n argocd deployment/argocd-redis \
    -o jsonpath='{.spec.template.spec.containers[?(@.name=="redis")].image}')"
redis_ready=
for registry in "" mirror.gcr.io/library docker.io/library; do
    if [[ -n "$registry" ]]; then
        echo "Redis did not start; trying $registry/${redis_image##*/}"
        kubectl set image -n argocd deployment/argocd-redis "redis=$registry/${redis_image##*/}"
    fi
    if kubectl rollout status -n argocd deployment/argocd-redis --timeout=3m; then
        redis_ready=1
        break
    fi
    kubectl describe pods -n argocd -l app.kubernetes.io/name=argocd-redis >&2 || true
done
[[ -n "$redis_ready" ]]
kubectl rollout status -n argocd deployment/argocd-repo-server --timeout=4m
kubectl rollout status -n argocd statefulset/argocd-application-controller --timeout=4m
# Without Redis no sync ever finishes, and the upgrade test then times out
# without a reason. Its image comes from public.ecr.aws, which sometimes
# refuses a CI runner, so fall back to the mirror copy of the same tag.
if ! kubectl rollout status -n argocd deployment/argocd-redis --timeout=90s; then
    kubectl describe pods -n argocd --selector=app.kubernetes.io/name=argocd-redis >&2 || true
    kubectl set image -n argocd deployment/argocd-redis \
        redis=mirror.gcr.io/library/redis:8.10.1-alpine@sha256:ef216d85ec44f4fdf7c0e6df2d1757a4734ed32fbb278cabd3181b5a27353b79
    kubectl rollout status -n argocd deployment/argocd-redis --timeout=4m
fi
