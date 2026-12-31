#!/usr/bin/env bash
# compress-charts.sh: recompress packaged Helm charts in place with the
# strongest gzip level; `helm package` uses a weaker one. Only the compression
# changes: the archive inside stays the same, byte for byte, or the script
# fails and leaves the package as it was.
#
# The release, the size check and the add-on installer image all use it (spec
# 058, specs/058-split-helm-chart/contracts/size-budget.md).
#
# Usage: hack/compress-charts.sh CHART.tgz...
set -euo pipefail

if [ $# -eq 0 ]; then
  echo "usage: compress-charts.sh CHART.tgz..." >&2
  exit 2
fi

for package in "$@"; do
  gzip -dc "${package}" | gzip -9n >"${package}.tmp"
  if ! cmp -s <(gzip -dc "${package}") <(gzip -dc "${package}.tmp"); then
    rm -f "${package}.tmp"
    echo "compress-charts: ${package} does not decompress to the same archive" >&2
    exit 1
  fi
  mv "${package}.tmp" "${package}"
done
