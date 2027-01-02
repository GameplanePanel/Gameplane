#!/usr/bin/env bash
# An offline render (helm template, Argo CD) cannot look up live Secrets. With both SFTP Secrets
# supplied, local mode must generate nothing, and the API and the SFTP pod must read the same token.
set -euo pipefail
cd "$(dirname "$0")/../../.."
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
helm dependency build charts/gameplane-sftp > /dev/null
for run in 1 2; do
  helm template gameplane charts/gameplane --namespace gameplane-system --set-string image.tag=dev \
    --kube-version 1.34.0 \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding \
    --values charts/gameplane/examples/argocd-values.yaml --set api.db.driver=sqlite > "$scratch/main.yaml"
  python3 charts/tests/install_values.py < "$scratch/main.yaml" > "$scratch/install.yaml"
  helm template gameplane-sftp charts/gameplane-sftp --namespace gameplane-system \
    --kube-version 1.34.0 --values "$scratch/install.yaml" --set hostKeySecret=own-host-key \
    --set serviceTokenSecret=own-token > "$scratch/addon.yaml"
  cat "$scratch/main.yaml" "$scratch/addon.yaml" > "$scratch/$run.yaml"
done
cmp "$scratch/1.yaml" "$scratch/2.yaml"
python3 - "$scratch/1.yaml" <<'PY'
import pathlib,sys,yaml
docs=[d for d in yaml.safe_load_all(pathlib.Path(sys.argv[1]).read_text()) if d]
secrets={d['metadata']['name'] for d in docs if d['kind']=='Secret'}
assert not secrets & {'gameplane-sftp-host-key','gameplane-sftp-service-token'}, secrets

def pod(name):
    hits=[d for d in docs if d['kind']=='Deployment' and d['metadata']['name']==name]
    assert len(hits)==1, (name, len(hits))
    return hits[0]['spec']['template']['spec']

volumes={v['name']:v for v in pod('gameplane-sftp')['volumes']}
assert volumes['service-token']['secret']['secretName']=='own-token', volumes['service-token']
assert volumes['host-key']['secret']['secretName']=='own-host-key', volumes['host-key']
record=next(d['data'] for d in docs if d['kind']=='ConfigMap' and d['metadata']['name']=='gameplane-addon-sftp')
assert record['serviceTokenSecret']=='own-token', record
assert record['hostKeySecret']=='own-host-key', record
roles={d['metadata']['name']:d['rules'] for d in docs if d['kind']=='Role'}
for role, secret in (('gameplane-api-sftp-service-token','own-token'), ('gameplane-api-sftp-host-key','own-host-key')):
    assert roles[role]==[{'apiGroups':[''],'resources':['secrets'],'resourceNames':[secret],'verbs':['get']}], roles[role]
print('sftp external Secret checks ok')
PY
