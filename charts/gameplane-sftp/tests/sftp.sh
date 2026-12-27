#!/usr/bin/env bash
# Render the SFTP endpoint in its modes and check the objects it owns (spec 040, US4).
set -euo pipefail
cd "$(dirname "$0")/../../.."
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
helm dependency build charts/gameplane-sftp > /dev/null
main() { # main <out> [helm --set args...]: the main chart alone
  local out="$1"; shift
  helm template gameplane charts/gameplane --set-string image.tag=dev,api.accessResetCheckpoint=fresh,api.db.driver=sqlite --namespace gameplane-system "$@" > "$out"
}
render() { # render <out> [helm --set args...]: the main chart in $install with the SFTP add-on beside it
  local out="$1"; shift
  python3 charts/tests/install_values.py < "$install" > "$scratch/install.yaml"
  helm template gameplane-sftp charts/gameplane-sftp --values "$scratch/install.yaml" --namespace gameplane-system "$@" > "$scratch/addon.yaml" || return 1
  cat "$install" "$scratch/addon.yaml" > "$out"
}
main "$scratch/off.yaml" --set sftp.enabled=false
main "$scratch/remote-main.yaml" --set api.enabled=false
install="$scratch/off.yaml"
render "$scratch/local.yaml"
render "$scratch/local-existing.yaml" --set useExistingLocalServiceToken=true \
  --set hostKeySecret=panel-host-key --set serviceTokenSecret=remote-only
render "$scratch/nodeport.yaml" --set serviceType=NodePort --set nodePort=30222 --set publicAddress=files.example.com:30222
render "$scratch/lb.yaml" --set serviceType=LoadBalancer --set loadBalancerIP=203.0.113.10
install="$scratch/remote-main.yaml"
render "$scratch/remote.yaml" \
  --set apiURL=https://panel.example.com --set serviceTokenSecret=panel-sftp-token
render "$scratch/remote-ca.yaml" \
  --set apiURL=https://panel.example.com --set serviceTokenSecret=panel-sftp-token \
  --set-string apiCASecret=true
install="$scratch/off.yaml"
render "$scratch/hostkey.yaml" --set hostKeySecret=panel-host-key
render "$scratch/metrics.yaml" --set serviceMonitor.enabled=true \
  --set serviceMonitor.scrapeNamespaceSelector.matchLabels.name=monitoring
# Remote mode must refuse a plain-HTTP central API URL.
install="$scratch/remote-main.yaml"
if render /dev/null \
  --set apiURL=http://panel.example.com --set serviceTokenSecret=panel-sftp-token 2>/dev/null; then
  echo 'apiURL=http:// rendered, want a failure' >&2
  exit 1
fi
install="$scratch/off.yaml"
if render /dev/null --set-string useExistingLocalServiceToken=false 2>/dev/null; then
  echo 'a string must not silently suppress the local Secret' >&2
  exit 1
fi
if render /dev/null --set useExistingLocalServiceToken=true \
  --set apiURL=https://panel.example.com --set serviceTokenSecret=remote-token 2>/dev/null; then
  echo 'remote mode must not accept local enrollment' >&2
  exit 1
fi
python3 - "$scratch" <<'PY'
import pathlib,sys,yaml
root=pathlib.Path(sys.argv[1])
SFTP_NAMES={'gameplane-sftp','gameplane-sftp-host-key','gameplane-sftp-service-token'}

def docs(name):
    return [d for d in yaml.safe_load_all((root/name).read_text()) if d]

def find(all_docs, kind, name):
    hits=[d for d in all_docs if d.get('kind')==kind and d['metadata']['name']==name]
    assert len(hits)<=1, (kind, name, len(hits))
    return hits[0] if hits else None

def env_of(all_docs):
    dep=find(all_docs,'Deployment','gameplane-sftp')
    assert dep is not None, 'missing Deployment gameplane-sftp'
    return {e['name']:e.get('value') for e in dep['spec']['template']['spec']['containers'][0].get('env') or []}

def record_of(all_docs):
    record=find(all_docs,'ConfigMap','gameplane-addon-sftp')
    return record and record['data']

def record_mount(pod):
    """The add-on's record is an optional volume, so the pod starts without the add-on and sees it later."""
    return [v['configMap'] for v in pod['volumes'] if v['name']=='addon-sftp']==[{'name':'gameplane-addon-sftp','optional':True}]

def check_secret_role(all_docs, name, secret_name):
    role=find(all_docs,'Role',name)
    assert role is not None, f'missing Role {name}'
    assert role['metadata']['namespace']=='gameplane-system', role['metadata']
    assert role['rules']==[{'apiGroups':[''],'resources':['secrets'],'resourceNames':[secret_name],'verbs':['get']}], role['rules']
    rb=find(all_docs,'RoleBinding',name)
    assert rb is not None and rb['roleRef']['name']==name, rb
    assert rb['subjects']==[{'kind':'ServiceAccount','name':'gameplane-api','namespace':'gameplane-system'}], rb['subjects']

# 1. Off: nothing the SFTP endpoint owns is rendered, and the API gets no SFTP env.
off=docs('off.yaml')
leftovers=[(d['kind'], d['metadata']['name']) for d in off
           if d.get('kind') in ('Deployment','Service','Secret','NetworkPolicy') and d['metadata']['name'] in SFTP_NAMES]
assert not leftovers, leftovers
for d in off:
    if d.get('kind')=='Deployment' and d['metadata']['name']=='gameplane-api':
        names={e['name'] for c in d['spec']['template']['spec']['containers'] for e in c.get('env') or []}
        assert not any(n.startswith('GAMEPLANE_SFTP_') for n in names), names

# 2. Local, default ClusterIP: Deployment, Service, both Secrets, NetworkPolicy.
local=docs('local.yaml')
svc=find(local,'Service','gameplane-sftp')
assert svc is not None and svc['spec']['type']=='ClusterIP', svc
assert 'nodePort' not in svc['spec']['ports'][0], svc['spec']['ports']
assert svc['spec']['ports'][0]['port']==2222, svc['spec']['ports']
hk=find(local,'Secret','gameplane-sftp-host-key')
assert hk is not None and hk['metadata']['annotations']['helm.sh/resource-policy']=='keep', hk
tok=find(local,'Secret','gameplane-sftp-service-token')
assert tok is not None and tok['metadata']['annotations']['helm.sh/resource-policy']=='keep', tok
env=env_of(local)
assert env['GAMEPLANE_SFTP_API_URL']=='https://gameplane-api.gameplane-system.svc:8443', env
assert env['GAMEPLANE_SFTP_SERVICE_TOKEN_FILE']=='/etc/gameplane/sftp-token/token', env
# GitOps can supply both Secrets. Local mode must never enroll a remote token.
existing=docs('local-existing.yaml')
assert find(existing,'Secret','gameplane-sftp-service-token') is None
assert find(existing,'Secret','gameplane-sftp-host-key') is None
for rendered, host_key in [(local,'gameplane-sftp-host-key'), (existing,'panel-host-key')]:
    api=find(rendered,'Deployment','gameplane-api')['spec']['template']['spec']
    assert record_mount(api), api['volumes']
    assert record_of(rendered)['serviceTokenSecret']=='gameplane-sftp-service-token', record_of(rendered)
    check_secret_role(rendered, 'gameplane-api-sftp-service-token', 'gameplane-sftp-service-token')
    daemon=find(rendered,'Deployment','gameplane-sftp')['spec']['template']['spec']
    mounts=[v['secret'] for v in daemon['volumes'] if v['name']=='service-token']
    assert mounts==[{'secretName':'gameplane-sftp-service-token','items':[{'key':'token','path':'token'}]}], mounts
    host_mounts=[v['secret'] for v in daemon['volumes'] if v['name']=='host-key']
    assert host_mounts==[{'secretName':host_key,'items':[{'key':'host_key','path':'host_key'}]}], host_mounts
np=find(local,'NetworkPolicy','gameplane-sftp')
assert np is not None, 'missing NetworkPolicy gameplane-sftp'
assert np['spec']['ingress'][0]['ports']==[{'protocol':'TCP','port':2222}], np['spec']['ingress']

# 3. NodePort: the fixed node port and the public address reach the chart output.
nodeport=docs('nodeport.yaml')
svc=find(nodeport,'Service','gameplane-sftp')
assert svc['spec']['type']=='NodePort', svc['spec']
assert svc['spec']['ports'][0]['nodePort']==30222, svc['spec']['ports']
assert record_of(nodeport)['publicAddress']=='files.example.com:30222', record_of(nodeport)

# 4. LoadBalancer: the requested external IP is set; no node port.
lb=find(docs('lb.yaml'),'Service','gameplane-sftp')
assert lb['spec']['type']=='LoadBalancer' and lb['spec']['loadBalancerIP']=='203.0.113.10', lb['spec']
assert 'nodePort' not in lb['spec']['ports'][0], lb['spec']['ports']

# 5. Remote (gateway-only, api.enabled=false): the pod logs in to the central panel with the
#    operator's token Secret, the chart makes no local token Secret, and egress is limited to
#    the central API's port.
remote=docs('remote.yaml')
env=env_of(remote)
assert env['GAMEPLANE_SFTP_API_URL']=='https://panel.example.com', env
assert find(remote,'Secret','gameplane-sftp-service-token') is None, 'remote mode must not render the local token Secret'
dep=find(remote,'Deployment','gameplane-sftp')
vols={v['name']:v for v in dep['spec']['template']['spec']['volumes']}
assert vols['service-token']['secret']['secretName']=='panel-sftp-token', vols['service-token']
assert 'api-ca' not in vols and 'GAMEPLANE_SFTP_CA_FILE' not in env
remote_ca=docs('remote-ca.yaml')
assert env_of(remote_ca)['GAMEPLANE_SFTP_CA_FILE']=='/etc/gameplane/sftp-ca/ca.crt'
ca_pod=find(remote_ca,'Deployment','gameplane-sftp')['spec']['template']['spec']
ca_secrets=[v['secret'] for v in ca_pod['volumes'] if v['name']=='api-ca']
assert ca_secrets==[{'secretName':'true','items':[{'key':'ca.crt','path':'ca.crt'}]}], ca_secrets
np=find(remote,'NetworkPolicy','gameplane-sftp')
egress_ports=[p['port'] for rule in np['spec']['egress'] for p in rule.get('ports') or []]
assert 443 in egress_ports, egress_ports

# 6. Host key Secret: the API reads it from the release namespace, so its Role must grant get on that
#    Secret name only. The default name is rendered by the chart; a custom name is supplied by the operator
#    and the add-on's record and the Role both carry it.
def api_env_of(all_docs, deployment='gameplane-api'):
    dep=find(all_docs,'Deployment',deployment)
    assert dep is not None, ('missing Deployment',deployment)
    return {e['name']:e.get('value') for c in dep['spec']['template']['spec']['containers'] for e in c.get('env') or []}

check_secret_role(local, 'gameplane-api-sftp-host-key', 'gameplane-sftp-host-key')
record=record_of(local)
assert record['hostKeySecret']=='gameplane-sftp-host-key', record
assert record['local']=='true' and record['port']=='2222', record
assert record['publicAddress']=='', record

hostkey=docs('hostkey.yaml')
assert record_of(hostkey)['hostKeySecret']=='panel-host-key', record_of(hostkey)
check_secret_role(hostkey, 'gameplane-api-sftp-host-key', 'panel-host-key')
assert find(hostkey,'Secret','gameplane-sftp-host-key') is None, 'custom hostKeySecret must not render the chart host key'

# The operator reserves the configured host key when it validates game inputs.
# It only needs the name, from the add-on's record. Keep the key material and endpoint token out of its pod.
for rendered, name in [(off,None), (local,'gameplane-sftp-host-key'), (hostkey,'panel-host-key'), (remote,'gameplane-sftp-host-key')]:
    record=record_of(rendered)
    assert (record['hostKeySecret'] if record else None)==name, record
    op=api_env_of(rendered,'gameplane-operator')
    assert not any(key.startswith('GAMEPLANE_SFTP_') for key in op), op
    op_pod=find(rendered,'Deployment','gameplane-operator')['spec']['template']['spec']
    assert record_mount(op_pod), op_pod['volumes']
    assert not [v for v in op_pod['volumes'] if 'sftp' in (v.get('secret') or {}).get('secretName','')], op_pod['volumes']
# 7. Transport and metrics hardening: no mode may use plain HTTP to the API, the local one uses mTLS,
#    /metrics is off unless a ServiceMonitor scrapes it, and the public Service never carries it.
env=env_of(local)
assert 'GAMEPLANE_SFTP_ALLOW_INSECURE_API' not in env, 'local mode must not allow plain HTTP'
assert env['GAMEPLANE_SFTP_PKI_DIR']=='/etc/gameplane/pki', env
assert env['GAMEPLANE_SFTP_METRICS_ADDR']=='', env
assert env['GAMEPLANE_SFTP_MAX_PREAUTH_PER_IP']=='8', env
dep=find(local,'Deployment','gameplane-sftp')
assert [p['name'] for p in dep['spec']['template']['spec']['containers'][0]['ports']]==['ssh'], dep['spec']['template']['spec']['containers'][0]['ports']
assert find(local,'Service','gameplane-sftp-metrics') is None, 'metrics Service rendered without sftp.serviceMonitor.enabled'
assert len(np_local:=find(local,'NetworkPolicy','gameplane-sftp')['spec']['ingress'])==1, np_local
assert 'GAMEPLANE_SFTP_ALLOW_INSECURE_API' not in env_of(remote), 'remote mode must not allow plain HTTP'

metrics=docs('metrics.yaml')
env=env_of(metrics)
assert env['GAMEPLANE_SFTP_METRICS_ADDR']==':9102', env
svc=find(metrics,'Service','gameplane-sftp')
assert [p['name'] for p in svc['spec']['ports']]==['ssh'], svc['spec']['ports']
msvc=find(metrics,'Service','gameplane-sftp-metrics')
assert msvc is not None and msvc['spec']['type']=='ClusterIP', msvc
assert msvc['spec']['ports']==[{'name':'metrics','port':9102,'targetPort':'metrics'}], msvc['spec']['ports']
sm=find(metrics,'ServiceMonitor','gameplane-sftp')
assert sm is not None and sm['spec']['selector']['matchLabels']=={'app.kubernetes.io/name':'gameplane-sftp-metrics'}, sm
ingress=find(metrics,'NetworkPolicy','gameplane-sftp')['spec']['ingress']
assert ingress[1]=={'from':[{'namespaceSelector':{'matchLabels':{'name':'monitoring'}}}],'ports':[{'protocol':'TCP','port':9102}]}, ingress
print('sftp chart checks ok')
PY
