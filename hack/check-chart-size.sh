#!/usr/bin/env bash
# check-chart-size.sh: measure every chart Gameplane publishes against the two
# size limits that make a chart impossible to install (spec 058,
# specs/058-split-helm-chart/contracts/size-budget.md).
#
#   package  A k3s HelmChart with embedded content, or a client-side apply by
#            Argo CD, stores the package as base64 in an annotation. Kubernetes
#            limits annotations to 262,144 bytes, so a package may be at most
#            196,608 bytes.
#   release  Helm stores each release (chart, values and rendered manifests,
#            gzip then base64) in one Secret, limited to 1,048,576 bytes.
#
# A chart over a limit fails the check: the release runs it this way before it
# publishes anything. Pull requests run it with --warn-only, which reports the
# same numbers and never fails because of a size. A chart that does not package
# or render fails both.
#
# Usage: hack/check-chart-size.sh [--warn-only] [--markdown FILE] [charts directory]
# Library charts are skipped: they are vendored into other charts and never
# packaged on their own. Measure with the Helm pinned in
# .devcontainer/versions.toml: Helm 4 packages the same chart a few kilobytes
# larger than Helm 3.
set -euo pipefail

PACKAGE_LIMIT=196608
# 30,000 bytes below the limit (SC-001): from here on, a chart is close.
PACKAGE_WARN=166608
RELEASE_LIMIT=1048576
# The same share of the limit (85%).
RELEASE_WARN=891289

root=$(cd "$(dirname "$0")/.." && pwd)
charts_dir="${root}/charts"
warn_only=false
markdown=""
while [ $# -gt 0 ]; do
  case "$1" in
    --warn-only) warn_only=true ;;
    --markdown)
      markdown=${2:?--markdown needs a file}
      shift
      ;;
    -*)
      echo "check-chart-size: unknown argument $1" >&2
      exit 2
      ;;
    *) charts_dir=$1 ;;
  esac
  shift
done

for tool in helm python3; do
  if ! command -v "${tool}" >/dev/null 2>&1; then
    echo "check-chart-size: ${tool} is not installed" >&2
    exit 2
  fi
done

out=$(mktemp -d)
trap 'rm -rf "${out}"' EXIT

# Package a copy, so that a dependency build never changes the checkout. The
# whole folder is copied because add-on charts depend on their neighbour
# gameplane-lib by a relative path.
cp -R "${charts_dir}" "${out}/src"

# The bytes Helm would store for a first install of the chart. Within 0.1% of
# the Secret a real install writes.
release_size() {
  local name=$1 package=$2 values="${out}/src/$1/ci/lint-values.yaml"
  local args=(--set-string "image.tag=dev")
  if [ "${name}" = "gameplane" ]; then
    # A render without a cluster must name the database. postgres is what a new
    # install gets, and the larger of the two.
    args+=(--set-string "api.accessResetCheckpoint=fresh,api.db.driver=postgres")
  fi
  if [ -f "${values}" ]; then
    args+=(--values "${values}")
  fi
  helm install "${name}" "${package}" --namespace gameplane-system --dry-run=client -o json "${args[@]}" |
    python3 -c 'import base64, gzip, sys; print(len(base64.b64encode(gzip.compress(sys.stdin.buffer.read(), 9))))'
}

# report LEVEL MESSAGE: one line on stderr, and an annotation in GitHub Actions.
report() {
  echo "check-chart-size: $2" >&2
  if [ "${GITHUB_ACTIONS:-}" = "true" ]; then
    echo "::$1 title=Helm chart size::$2"
  fi
}

percent() { echo "$((100 * $1 / $2))%"; }

rows=()
too_big=0
incomplete=0
found=0
total=0
printf '%-36s %10s %6s %10s %6s  %s\n' "chart" "package" "used" "release" "used" "state"
# The CRD chart sits inside the main chart and is published on its own too.
for chart_file in "${charts_dir}"/*/Chart.yaml "${charts_dir}"/gameplane/charts/*/Chart.yaml; do
  [ -f "${chart_file}" ] || continue
  chart=$(dirname "${chart_file}")
  name=$(basename "${chart}")
  if grep -Eq '^type:[[:space:]]*library[[:space:]]*$' "${chart_file}"; then
    continue
  fi
  found=$((found + 1))

  work="${out}/src/${chart#"${charts_dir}"/}"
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
  # What the release publishes is the recompressed package.
  "${root}/hack/compress-charts.sh" "${package}"
  size=$(wc -c <"${package}" | tr -d '[:space:]')
  release=$(release_size "${name}" "${package}")
  total=$((total + size))

  state="ok"
  icon="✅"
  if [ "${size}" -gt "${PACKAGE_LIMIT}" ] || [ "${release}" -gt "${RELEASE_LIMIT}" ]; then
    state="too big"
    icon="❌"
    too_big=1
  elif [ "${size}" -gt "${PACKAGE_WARN}" ] || [ "${release}" -gt "${RELEASE_WARN}" ]; then
    state="close"
    icon="⚠️"
  fi
  printf '%-36s %10d %6s %10d %6s  %s\n' "${name}" "${size}" "$(percent "${size}" "${PACKAGE_LIMIT}")" \
    "${release}" "$(percent "${release}" "${RELEASE_LIMIT}")" "${state}"
  rows+=("| \`${name}\` | ${size} ($(percent "${size}" "${PACKAGE_LIMIT}")) | ${release} ($(percent "${release}" "${RELEASE_LIMIT}")) | ${icon} ${state} |")

  numbers="package ${size} of ${PACKAGE_LIMIT} bytes, release Secret ${release} of ${RELEASE_LIMIT} bytes"
  if [ "${state}" = "too big" ] && [ "${warn_only}" = false ]; then
    report error "${name} is too big to install: ${numbers}"
  elif [ "${state}" = "too big" ]; then
    report warning "${name} is too big to install and blocks the next release: ${numbers}"
  elif [ "${state}" = "close" ]; then
    report warning "${name} is close to a size limit: ${numbers}"
  fi
done

if [ "${found}" -eq 0 ]; then
  echo "check-chart-size: no chart found in ${charts_dir}" >&2
  exit 2
fi
printf '%-36s %10d\n' "total" "${total}"

if [ -n "${markdown}" ]; then
  {
    echo "<!-- gameplane-chart-size -->"
    echo "## Helm chart sizes"
    echo
    if [ "${too_big}" -eq 1 ]; then
      echo "❌ **A chart is too big to install.** This does not block merging, but the release refuses to publish until it is smaller."
      echo
    fi
    echo "| Chart | Package (limit ${PACKAGE_LIMIT}) | Release Secret (limit ${RELEASE_LIMIT}) | State |"
    echo "|---|---:|---:|---|"
    printf '%s\n' "${rows[@]}"
    echo
    echo "_Bytes. A chart is \"close\" from 85% of a limit. Never blocks a pull request; a chart over a limit blocks the release._"
  } >"${markdown}"
fi

# Every add-on the main chart refuses an old setting for must have been measured.
split="${charts_dir}/gameplane/templates/_split.tpl"
if [ -f "${split}" ]; then
  while read -r addon; do
    if [ ! -d "${out}/pkg/${addon}" ]; then
      echo "check-chart-size: ${addon} is named in ${split} but has no chart" >&2
      incomplete=1
    fi
  done < <(awk '/define "gameplane.oldSettings"/{on=1; next} /end -/{on=0} on && NF==2 {print $2}' "${split}" | sort -u)
fi

if [ "${incomplete}" -eq 1 ]; then
  exit 1
fi
if [ "${too_big}" -eq 1 ] && [ "${warn_only}" = false ]; then
  exit 1
fi
