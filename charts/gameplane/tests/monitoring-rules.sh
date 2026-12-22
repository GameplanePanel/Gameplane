#!/usr/bin/env bash
# Render and evaluate shipped rules in CI, using the same Prometheus as E2E.
set -euo pipefail
cd "$(dirname "$0")/../../.."
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
helm template gameplane charts/gameplane --set-string image.tag=dev -f docs/examples/monitoring/gameplane-values.yaml \
  --set 'operator.gameNamespaces={tenant-b,gameplane-games}' > "$scratch/rendered.yaml"
python3 - "$scratch" <<'PY'
import pathlib,sys,yaml
root=pathlib.Path(sys.argv[1])
groups=[]
monitors={}
for document in yaml.safe_load_all((root/'rendered.yaml').read_text()):
    if document and document.get('kind')=='PrometheusRule':
        groups.extend(document['spec']['groups'])
    if document and document.get('kind')=='PodMonitor':
        monitors[document['metadata']['name']]=document['spec']['namespaceSelector']['matchNames']
expected=['gameplane-games','tenant-b']
assert monitors=={'gameplane-agent':expected,'gameplane-tunnel':expected}, monitors
(root/'rules.yaml').write_text(yaml.safe_dump({'groups':groups}))
PY
cp charts/gameplane/tests/monitoring-rules.test.yaml "$scratch/tests.yaml"
# mktemp creates a private directory, but promtool runs as the image's nobody
# user. These generated fixtures contain no credentials and are mounted read-only.
chmod 755 "$scratch"
chmod 644 "$scratch/rules.yaml" "$scratch/tests.yaml"
docker run --rm --volume "$scratch:/work:ro" --workdir /work --entrypoint /bin/promtool \
  prom/prometheus:v3.13.4 test rules tests.yaml

# Control-plane alerts, rendered with every optional component enabled.
helm template gameplane charts/gameplane --namespace gameplane-system --set-string image.tag=dev \
  -f docs/examples/monitoring/gameplane-values.yaml --set 'operator.gameNamespaces={tenant-b,gameplane-games}' \
  --set sftp.enabled=true --set dns.enabled=true --set dns.clusterID=test \
  --set dns.managers.cloudflare.enabled=true > "$scratch/platform.yaml"
python3 - "$scratch" <<'PY'
import pathlib,sys,yaml
root=pathlib.Path(sys.argv[1])
groups=[g for d in yaml.safe_load_all((root/'platform.yaml').read_text())
        if d and d.get('kind')=='PrometheusRule' and d['metadata']['name'] in ('gameplane-platform','gameplane-workloads')
        for g in d['spec']['groups']]
assert groups, 'gameplane-platform rule not rendered'
(root/'platform-rules.yaml').write_text(yaml.safe_dump({'groups':groups}))
PY
cp charts/gameplane/tests/platform-rules.test.yaml "$scratch/platform-tests.yaml"
chmod 644 "$scratch/platform-rules.yaml" "$scratch/platform-tests.yaml"
docker run --rm --volume "$scratch:/work:ro" --workdir /work --entrypoint /bin/promtool \
  prom/prometheus:v3.13.4 test rules platform-tests.yaml
