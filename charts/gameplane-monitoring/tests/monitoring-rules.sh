#!/usr/bin/env bash
# Render and evaluate shipped rules in CI, using the same Prometheus as E2E.
set -euo pipefail
cd "$(dirname "$0")/../../.."
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
helm dependency build charts/gameplane-monitoring > /dev/null
helm dependency build charts/gameplane-dns > /dev/null
helm dependency build charts/gameplane-sftp > /dev/null
# The add-on takes the shape of the install from a render of the main chart.
helm template gameplane charts/gameplane --set-string image.tag=dev,api.accessResetCheckpoint=fresh,api.db.driver=sqlite \
  --set 'operator.gameNamespaces={tenant-b,gameplane-games}' > "$scratch/main.yaml"
python3 charts/tests/install_values.py < "$scratch/main.yaml" > "$scratch/install.yaml"
helm template gameplane-monitoring charts/gameplane-monitoring -f "$scratch/install.yaml" \
  -f docs/examples/monitoring/gameplane-monitoring-values.yaml > "$scratch/rendered.yaml"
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
cp charts/gameplane-monitoring/tests/monitoring-rules.test.yaml "$scratch/tests.yaml"
# mktemp creates a private directory, but promtool runs as the image's nobody
# user. These generated fixtures contain no credentials and are mounted read-only.
chmod 755 "$scratch"
chmod 644 "$scratch/rules.yaml" "$scratch/tests.yaml"
docker run --rm --volume "$scratch:/work:ro" --workdir /work --entrypoint /bin/promtool \
  prom/prometheus:v3.13.4 test rules tests.yaml
# The alerts on certificates are in the same rules (spec 057).
cp charts/gameplane-monitoring/tests/certificate-rules.test.yaml "$scratch/certificate-tests.yaml"
chmod 644 "$scratch/certificate-tests.yaml"
docker run --rm --volume "$scratch:/work:ro" --workdir /work --entrypoint /bin/promtool \
  prom/prometheus:v3.13.4 test rules certificate-tests.yaml

# Control-plane alerts, rendered with every optional component enabled. SFTP
# and DNS bring the rules of their own targets.
helm template gameplane charts/gameplane --namespace gameplane-system --set-string image.tag=dev,api.accessResetCheckpoint=fresh,api.db.driver=sqlite \
  --set 'operator.gameNamespaces={tenant-b,gameplane-games}' > "$scratch/platform.yaml"
python3 charts/tests/install_values.py < "$scratch/platform.yaml" > "$scratch/platform-install.yaml"
printf -- '---\n' >> "$scratch/platform.yaml"
helm template gameplane-monitoring charts/gameplane-monitoring --namespace gameplane-system -f "$scratch/platform-install.yaml" \
  -f docs/examples/monitoring/gameplane-monitoring-values.yaml >> "$scratch/platform.yaml"
printf -- '---\n' >> "$scratch/platform.yaml"
helm template gameplane-dns charts/gameplane-dns --namespace gameplane-system -f "$scratch/platform-install.yaml" \
  --set offlineCertificates=true --set clusterID=test --set managers.cloudflare.enabled=true \
  --set serviceMonitor.enabled=true --set prometheusRule.enabled=true >> "$scratch/platform.yaml"
printf -- '---\n' >> "$scratch/platform.yaml"
helm template gameplane-sftp charts/gameplane-sftp --namespace gameplane-system -f "$scratch/platform-install.yaml" \
  --set serviceMonitor.enabled=true --set prometheusRule.enabled=true >> "$scratch/platform.yaml"
python3 - "$scratch" <<'PY'
import pathlib,sys,yaml
root=pathlib.Path(sys.argv[1])
groups=[g for d in yaml.safe_load_all((root/'platform.yaml').read_text())
        if d and d.get('kind')=='PrometheusRule' and d['metadata']['name'] in ('gameplane-platform','gameplane-workloads','gameplane-sftp','gameplane-dns')
        for g in d['spec']['groups']]
assert groups, 'gameplane-platform rule not rendered'
(root/'platform-rules.yaml').write_text(yaml.safe_dump({'groups':groups}))
PY
cp charts/gameplane-monitoring/tests/platform-rules.test.yaml "$scratch/platform-tests.yaml"
chmod 644 "$scratch/platform-rules.yaml" "$scratch/platform-tests.yaml"
docker run --rm --volume "$scratch:/work:ro" --workdir /work --entrypoint /bin/promtool \
  prom/prometheus:v3.13.4 test rules platform-tests.yaml

# Alerts of the bundled panel database (spec 055), rendered for a standalone
# panel, which gets no other rule: with three copies (the default), with two,
# and with one, which has no copy that could confirm.
for copies in 3 2 1; do
  helm template gameplane charts/gameplane --namespace gameplane-system --set-string image.tag=dev,api.accessResetCheckpoint=fresh \
    --set api.standalone=true --set operator.enabled=false \
    --set api.db.driver=postgres --set api.db.bundled.instances="$copies" --api-versions postgresql.cnpg.io/v1 \
    --api-versions postgresql.cnpg.io/v1/DatabaseRole > "$scratch/database.yaml"
  python3 charts/tests/install_values.py < "$scratch/database.yaml" > "$scratch/database-install.yaml"
  printf -- '---\n' >> "$scratch/database.yaml"
  helm template gameplane-monitoring charts/gameplane-monitoring --namespace gameplane-system -f "$scratch/database-install.yaml" \
    -f docs/examples/monitoring/gameplane-monitoring-values.yaml >> "$scratch/database.yaml"
  python3 - "$scratch" "$copies" <<'PY'
import pathlib,sys,yaml
root,copies=pathlib.Path(sys.argv[1]),int(sys.argv[2])
docs=[d for d in yaml.safe_load_all((root/'database.yaml').read_text()) if d]
rules=[d for d in docs if d.get('kind')=='PrometheusRule']
assert [d['metadata']['name'] for d in rules]==['gameplane-database'], [d['metadata']['name'] for d in rules]
monitors=[d['metadata']['name'] for d in docs if d.get('kind')=='PodMonitor']
assert monitors==['gameplane-db'], monitors
alerts=[r['alert'] for g in rules[0]['spec']['groups'] for r in g['rules']]
want=['GameplaneDatabaseCopiesMissing','GameplaneDatabaseNoConfirmingCopy','GameplaneDatabaseBackupStale']
if copies==1: want.remove('GameplaneDatabaseNoConfirmingCopy')
assert alerts==want, alerts
# The metric of the alert comes from a query that the database is told to run.
cluster=[d for d in docs if d.get('kind')=='Cluster' and d['apiVersion'].startswith('postgresql.cnpg.io/')][0]
queries=[d for d in docs if d.get('kind')=='ConfigMap' and d['metadata']['name']=='gameplane-db-monitoring']
if copies==1:
    assert not queries and 'monitoring' not in cluster['spec'], (queries, cluster['spec'].get('monitoring'))
else:
    assert cluster['spec']['monitoring']['customQueriesConfigMap']==[{'name':'gameplane-db-monitoring','key':'queries'}]
    query=yaml.safe_load(queries[0]['data']['queries'])['gameplane_replication']
    assert query['primary'] is True and list(query['metrics'][0])==['confirming'], query
    assert queries[0]['metadata']['labels']['cnpg.io/reload']=='', queries[0]['metadata']['labels']
name='database-rules.yaml' if copies==3 else 'database-rules-%d.yaml' % copies
(root/name).write_text(yaml.safe_dump({'groups':rules[0]['spec']['groups']}))
PY
done
cp charts/gameplane-monitoring/tests/database-rules.test.yaml "$scratch/database-tests.yaml"
cp charts/gameplane-monitoring/tests/database-rules-2.test.yaml "$scratch/database-tests-2.yaml"
chmod 644 "$scratch"/database-rules*.yaml "$scratch"/database-tests*.yaml
docker run --rm --volume "$scratch:/work:ro" --workdir /work --entrypoint /bin/promtool \
  prom/prometheus:v3.13.4 test rules database-tests.yaml database-tests-2.yaml
