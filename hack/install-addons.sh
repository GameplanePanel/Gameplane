#!/usr/bin/env bash
# install-addons.sh: install Gameplane add-on charts (spec 058) from the
# working tree into a cluster that already runs the main chart. For dev and
# test clusters; a real install uses the published charts.
#
# Usage: hack/install-addons.sh [options] <add-on>... [-- <helm arguments>]
#   <add-on>            name without the gameplane- prefix, e.g. telemetry-receiver
#   --namespace NS      namespace of the gameplane release (default gameplane-system)
#   --kube-context CTX  kube context (default: the current one)
#   --uninstall         remove the named add-ons instead
#   -- ...              passed to helm for every add-on, e.g. --set-string image.tag=dev
#
# After installing, the API is restarted. It would find a new add-on by itself
# within two minutes, when the kubelet refreshes the mounted presence record,
# but a restart makes it read the record before it does anything else. With
# the telemetry receiver that matters: a dev or CI install must never send a
# report to the project's own provider (spec 022 R17), not even in those two
# minutes.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "${root}"

namespace=gameplane-system
uninstall=false
helm_context=()
kubectl_context=()
helm_args=()
addons=()
while (($#)); do
  case "$1" in
    --namespace) namespace=$2; shift 2 ;;
    --kube-context) helm_context=(--kube-context "$2"); kubectl_context=(--context "$2"); shift 2 ;;
    --uninstall) uninstall=true; shift ;;
    --) shift; helm_args=("$@"); break ;;
    -*) echo "install-addons: unknown option $1" >&2; exit 2 ;;
    *) addons+=("$1"); shift ;;
  esac
done

if ((${#addons[@]} == 0)); then
  exit 0
fi

for addon in "${addons[@]}"; do
  chart="charts/gameplane-${addon}"
  if [ ! -f "${chart}/Chart.yaml" ]; then
    echo "install-addons: no add-on chart ${chart}; known: $(hack/list-charts.sh --names | sed 's/^gameplane-//' | tr '\n' ' ')" >&2
    exit 2
  fi
done

if [ "${uninstall}" = true ]; then
  for addon in "${addons[@]}"; do
    helm uninstall "gameplane-${addon}" ${helm_context[@]+"${helm_context[@]}"} --namespace "${namespace}" --ignore-not-found
  done
  exit 0
fi

for addon in "${addons[@]}"; do
  chart="charts/gameplane-${addon}"
  helm dependency build "${chart}" > /dev/null
  echo "helm upgrade --install gameplane-${addon}"
  helm upgrade --install "gameplane-${addon}" "${chart}" ${helm_context[@]+"${helm_context[@]}"} \
    --namespace "${namespace}" --wait --timeout 5m ${helm_args[@]+"${helm_args[@]}"}
done

kubectl=(kubectl ${kubectl_context[@]+"${kubectl_context[@]}"} --namespace "${namespace}")
if "${kubectl[@]}" get deployment gameplane-api > /dev/null 2>&1; then
  "${kubectl[@]}" rollout restart deployment/gameplane-api
  "${kubectl[@]}" rollout status deployment/gameplane-api --timeout 5m
fi
