#!/usr/bin/env bash
# list-charts.sh: print the add-on charts of charts/ (spec 058), one per line,
# in a stable order. An add-on chart is a folder charts/gameplane-<name>/ with
# a Chart.yaml that is not a library chart. The main chart (charts/gameplane)
# and the CRD chart inside it are not listed: callers name them themselves.
#
# Usage: hack/list-charts.sh [--names|--libraries]
#   (no flag)    paths relative to the repository root, e.g. charts/gameplane-dns
#   --names      chart names only, e.g. gameplane-dns
#   --libraries  paths of the library charts instead (charts/gameplane-lib)
#
# CI and the release use it so that a new add-on chart is linted, rendered,
# measured and published without a workflow edit.
set -euo pipefail

mode=${1:-paths}
root=$(cd "$(dirname "$0")/.." && pwd)
cd "${root}"

for chart_file in charts/*/Chart.yaml; do
  [ -f "${chart_file}" ] || continue
  chart=$(dirname "${chart_file}")
  name=$(basename "${chart}")
  [ "${name}" = "gameplane" ] && continue
  library=false
  if grep -Eq '^type:[[:space:]]*library[[:space:]]*$' "${chart_file}"; then
    library=true
  fi
  case "${mode}" in
    --libraries) [ "${library}" = true ] && printf '%s\n' "${chart}" ;;
    --names) [ "${library}" = false ] && printf '%s\n' "${name}" ;;
    paths) [ "${library}" = false ] && printf '%s\n' "${chart}" ;;
    *)
      echo "list-charts: unknown argument ${mode}" >&2
      exit 2
      ;;
  esac
done
exit 0
