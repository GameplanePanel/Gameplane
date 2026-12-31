#!/usr/bin/env bash
# package-addons.sh: package the add-on charts for the addon-installer image
# (operator/Dockerfile.addon-installer), one <chart>.tgz each, and write their
# version to VERSION. A release version is written into the charts the way the
# release workflow does it; any other version (dev, edge-<sha>, e2e) keeps the
# version of the source charts, like an install from a checkout.
#
# Usage: hack/package-addons.sh <output directory> <version>
set -euo pipefail

out=$1
version=${2#v}
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

mkdir -p "${out}" "${work}/hack"
cp -R "${root}/charts" "${work}/charts"
cp "${root}/hack/list-charts.sh" "${work}/hack/"
cd "${work}"

mapfile -t addons < <(hack/list-charts.sh)
mapfile -t libraries < <(hack/list-charts.sh --libraries)
if [[ "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  for chart in "${addons[@]}" "${libraries[@]}"; do
    sed -i -e "s/^version: .*/version: ${version}/" -e "s/^appVersion: .*/appVersion: \"${version}\"/" \
      -e '/^  gameplane\.local\/source-checkout:/d' "${chart}/Chart.yaml"
  done
fi

versions=()
packages=()
for chart in "${addons[@]}"; do
  name=$(basename "${chart}")
  helm dependency build "${chart}" >/dev/null
  helm package "${chart}" --destination "${work}" >/dev/null
  chart_version=$(sed -n 's/^version: //p' "${chart}/Chart.yaml")
  mv "${work}/${name}-${chart_version}.tgz" "${out}/${name}.tgz"
  versions+=("${chart_version}")
  packages+=("${out}/${name}.tgz")
done
if [ "$(printf '%s\n' "${versions[@]}" | sort -u | wc -l)" -ne 1 ]; then
  echo "package-addons: the add-on charts do not share one version: ${versions[*]}" >&2
  exit 1
fi
# The same packages as the release publishes.
GOWORK=off go run "${root}/hack/shrink-chart/main.go" "${packages[@]}"
printf '%s\n' "${versions[0]}" > "${out}/VERSION"
