#!/usr/bin/env bash
# check-chart-size.sh: package every chart of charts/ the way the release
# does and fail when one is over its size budget (spec 058,
# specs/058-split-helm-chart/contracts/size-budget.md).
#
# A k3s HelmChart with embedded content stores the package as base64 in an
# object that Kubernetes limits to 262,144 bytes, so a packaged chart may be
# at most 196,608 bytes. Raising a budget below is a reviewed decision: change
# the contract file in the same pull request.
#
# Usage: hack/check-chart-size.sh [charts directory]
# Library charts are skipped: they are vendored into other charts and never
# packaged on their own. Measure with the Helm pinned in
# .devcontainer/versions.toml: Helm 4 packages the same chart a few kilobytes
# larger than Helm 3.
set -euo pipefail

EMBED_LIMIT=196608
# 30,000 bytes below the limit (SC-001): room for the main chart to grow.
MAIN_BUDGET=166608
ADDON_BUDGET=${EMBED_LIMIT}

root=$(cd "$(dirname "$0")/.." && pwd)
charts_dir=${1:-"${root}/charts"}

if ! command -v helm >/dev/null 2>&1; then
  echo "check-chart-size: helm is not installed" >&2
  exit 2
fi

out=$(mktemp -d)
trap 'rm -rf "${out}"' EXIT

# Package a copy, so that a dependency build never changes the checkout. The
# whole folder is copied because add-on charts depend on their neighbour
# gameplane-lib by a relative path.
cp -R "${charts_dir}" "${out}/src"

failed=0
found=0
total=0
printf '%-36s %10s %10s %10s\n' "chart" "bytes" "budget" "room"
for chart_file in "${charts_dir}"/*/Chart.yaml; do
  [ -f "${chart_file}" ] || continue
  chart=$(dirname "${chart_file}")
  name=$(basename "${chart}")
  if grep -Eq '^type:[[:space:]]*library[[:space:]]*$' "${chart_file}"; then
    continue
  fi
  found=$((found + 1))

  work="${out}/src/${name}"
  mkdir -p "${out}/pkg/${name}"
  if grep -Eq '^dependencies:' "${work}/Chart.yaml"; then
    helm dependency build "${work}" >/dev/null
  fi
  helm package "${work}" -d "${out}/pkg/${name}" >/dev/null

  package=$(find "${out}/pkg/${name}" -name '*.tgz' -type f | head -n 1)
  if [ -z "${package}" ]; then
    echo "check-chart-size: helm package wrote no file for ${name}" >&2
    exit 2
  fi
  size=$(wc -c <"${package}" | tr -d '[:space:]')

  total=$((total + size))
  budget=${ADDON_BUDGET}
  if [ "${name}" = "gameplane" ]; then
    budget=${MAIN_BUDGET}
  fi
  room=$((budget - size))
  printf '%-36s %10d %10d %10d\n' "${name}" "${size}" "${budget}" "${room}"
  if [ "${room}" -lt 0 ]; then
    echo "check-chart-size: ${name} is ${size} bytes, $((-room)) over its budget of ${budget}" >&2
    failed=1
  fi
done

if [ "${found}" -eq 0 ]; then
  echo "check-chart-size: no chart found in ${charts_dir}" >&2
  exit 2
fi
printf '%-36s %10d\n' "total" "${total}"
# Every add-on the main chart refuses an old setting for must have been measured.
split="${charts_dir}/gameplane/templates/_split.tpl"
if [ -f "${split}" ]; then
  while read -r addon; do
    if [ ! -d "${out}/pkg/${addon}" ]; then
      echo "check-chart-size: ${addon} is named in ${split} but has no chart" >&2
      failed=1
    fi
  done < <(awk '/define "gameplane.oldSettings"/{on=1; next} /end -/{on=0} on && NF==2 {print $2}' "${split}" | sort -u)
fi
exit "${failed}"
