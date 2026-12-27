#!/usr/bin/env bash
# Check the shipped Grafana dashboards: structure, rendering, PromQL syntax and
# that the gameplane_* metrics they and the alerts read exist in the sources.
set -euo pipefail
cd "$(dirname "$0")/../../.."
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
helm dependency build charts/gameplane-monitoring > /dev/null
# The add-on takes the shape of the install from a render of the main chart.
helm template gameplane charts/gameplane --set-string image.tag=dev,api.accessResetCheckpoint=fresh,api.db.driver=sqlite \
  --set 'operator.gameNamespaces={tenant-b,gameplane-games}' > "$scratch/main.yaml"
python3 charts/tests/install_values.py < "$scratch/main.yaml" > "$scratch/install.yaml"
helm template gameplane-monitoring charts/gameplane-monitoring -f "$scratch/install.yaml" \
  -f docs/examples/monitoring/gameplane-monitoring-values.yaml > "$scratch/rendered.yaml"
python3 - "$scratch" <<'PY'
import json,pathlib,re,sys,yaml
root=pathlib.Path(sys.argv[1])
documents=[d for d in yaml.safe_load_all((root/'rendered.yaml').read_text()) if d]
embedded={}
for d in documents:
    if d.get('kind')=='ConfigMap':
        embedded.update({k:v for k,v in d.get('data',{}).items() if k.startswith('gameplane-') and k.endswith('.json')})

# Dashboards that predate panel descriptions.
undescribed={'gameplane-operator','gameplane-workloads'}
# Metrics exported by submodules, which may not be checked out.
external={'gameplane_sftp_'+n for n in ('sessions','logins_total','bytes_total','preauth_rejected_total',
    'revoked_total','unconfirmed_closed_total')}
external|={'gameplane_tunnel_'+n for n in ('ready','connection_known','connection_supported',
    'flow_rejections_total','udp_queue_drops_total')}

def walk(panels):
    for p in panels:
        yield p
        yield from walk(p.get('panels',[]))

exprs=[]
uids=set()
files=sorted(pathlib.Path('charts/gameplane-monitoring/dashboards').glob('*.json'))
assert files, 'no dashboards'
for f in files:
    dashboard=json.loads(f.read_text())
    uid=dashboard['uid']
    assert uid==f.stem, f'{f.name}: uid {uid} must equal the file name'
    assert uid not in uids, f'duplicate uid {uid}'
    uids.add(uid)
    assert f.name in embedded, f'{f.name} is not rendered in a ConfigMap'
    assert json.loads(embedded[f.name])==dashboard, f'{f.name} is altered by rendering'
    variables=dashboard['templating']['list']
    assert any(v['name']=='datasource' and v['type']=='datasource' for v in variables), f'{f.name}: no datasource variable'
    exprs+=[(f.name,v['definition']) for v in variables if v['type']=='query']
    ids=[p['id'] for p in walk(dashboard['panels'])]
    assert len(ids)==len(set(ids)), f'{f.name}: duplicate panel id'
    for p in walk(dashboard['panels']):
        if p['type']=='row':
            continue
        assert uid in undescribed or p.get('description'), f'{f.name}: panel {p["title"]!r} has no description'
        assert p.get('targets'), f'{f.name}: panel {p["title"]!r} has no query'
        exprs+=[(f.name,t['expr']) for t in p['targets']]

def substitute(expr):
    # label_values() is a Grafana function: check the selector it wraps.
    match=re.fullmatch(r'label_values\((.*),\s*\w+\)',expr)
    if match:
        expr=match[1]
    expr=re.sub(r'\$__(rate_interval|interval|range)\b','5m',expr)
    return re.sub(r'\$\{?(datasource|namespace|server)\b\}?','.*',expr)

rules=[{'record':f'dashboard:query{i}','expr':substitute(e)} for i,(_,e) in enumerate(exprs)]
(root/'rules.yaml').write_text(yaml.safe_dump({'groups':[{'name':'dashboards','rules':rules}]},width=10**6))

exprs+=[('alert '+r['alert'],r['expr']) for d in documents if d.get('kind')=='PrometheusRule'
        for g in d['spec']['groups'] for r in g['rules'] if 'alert' in r]
sources=''.join(p.read_text() for p in pathlib.Path('.').rglob('*.go')
    if not p.name.endswith('_test.go') and 'node_modules' not in p.parts)
missing={}
for origin,expr in exprs:
    code=re.sub(r'"(?:[^"\\]|\\.)*"','""',expr)  # drop label values
    for name in re.findall(r'\bgameplane_[a-z0-9_]+',code):
        if name=='gameplane_component' or name in external:  # a target label
            continue
        base=re.sub(r'_(bucket|sum|count)$','',name)
        if f'"{name}"' not in sources and f'"{base}"' not in sources:
            missing.setdefault(name,set()).add(origin)
if missing:
    sys.exit('metrics not found in the Go sources: '+
             '; '.join(f'{n} ({", ".join(sorted(o))})' for n,o in sorted(missing.items())))
PY
# promtool runs as the image's nobody user; see monitoring-rules.sh.
chmod 755 "$scratch"
chmod 644 "$scratch/rules.yaml"
docker run --rm --volume "$scratch:/work:ro" --workdir /work --entrypoint /bin/promtool \
  prom/prometheus:v3.13.4 check rules --lint=none rules.yaml
