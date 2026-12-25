#!/usr/bin/env bash
# An offline render (helm template, Argo CD) cannot look up live Secrets. With both SFTP Secrets
# supplied, local mode must generate nothing, and the API and the SFTP pod must read the same token.
set -euo pipefail
cd "$(dirname "$0")/../../.."
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
for run in 1 2; do
  helm template gameplane charts/gameplane --namespace gameplane-system --set-string image.tag=dev \
    --kube-version 1.34.0 \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy \
    --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding \
    --values charts/gameplane/examples/argocd-values.yaml \
    --set sftp.enabled=true --set sftp.hostKeySecret=own-host-key \
    --set sftp.serviceTokenSecret=own-token > "$scratch/$run.yaml"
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
env={e['name']:e for c in pod('gameplane-api')['containers'] for e in c.get('env') or []}
seed=env['GAMEPLANE_SFTP_LOCAL_SERVICE_TOKEN']['valueFrom']['secretKeyRef']
assert seed=={'name':'own-token','key':'token'}, seed
assert env['GAMEPLANE_SFTP_HOST_KEY_SECRET']['value']=='own-host-key', env['GAMEPLANE_SFTP_HOST_KEY_SECRET']
print('sftp external Secret checks ok')
PY
