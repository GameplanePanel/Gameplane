#!/usr/bin/env bash
# check-old-chart-settings.sh: fail when a setting that left the main chart for
# an add-on chart (spec 058) is named where people would copy it from.
#
# The settings may still be named by the upgrade guide, the changelog, specs,
# archived docs, the refusal in the main chart, and the tests of that refusal.
# serviceMonitors.enabled is not checked: the monitoring add-on has a setting
# of the same name.
#
# Submodules are not searched: each repository owns its own docs.
set -euo pipefail

cd "$(dirname "$0")/.."

pattern='(^|[^A-Za-z0-9_.-])(dns\.enabled|sftp\.enabled|mcpServer\.[a-z]|api\.audit\.webhook\.syslogBridge|api\.telemetry\.receiver|grafanaDashboards\.enabled|prometheusRules\.enabled|capture\.nodeDiagnostics\.)'

allowed=(
  ':!docs/upgrades/split-charts.md'
  ':!docs/archive'
  ':!changelog'
  ':!CHANGELOG.md'
  ':!specs'
  ':!charts/gameplane/templates/_split.tpl'
  ':!charts/gameplane/testdata'
  ':!charts/tests'
  ':(exclude,glob)charts/*/tests/**'
  ':!test/e2e'
  ':!.github/workflows/ci.yaml'
  ':!hack/check-old-chart-settings.sh'
)

# git grep exits 1 when nothing matches, which is the good case here.
status=0
found=$(git grep -nIE "${pattern}" -- . "${allowed[@]}") || status=$?
if [ "${status}" -gt 1 ]; then
  echo "check-old-chart-settings: git grep failed" >&2
  exit "${status}"
fi
if [ -n "${found}" ]; then
  echo "These lines name a setting that is no longer in the main chart (docs/upgrades/split-charts.md):" >&2
  echo "${found}" >&2
  exit 1
fi
echo "✓ No old chart setting is named outside the upgrade guide"
