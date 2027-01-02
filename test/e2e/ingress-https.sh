#!/usr/bin/env bash
# ingress-https.sh: the chart's Ingress reaches the dashboard over HTTPS through
# ingress-nginx, with no setting from the admin (spec 057 FR-035), and with the
# settings of docs/networking.md it also verifies the certificate.
#
# Applies the chart's real Ingress in front of a small server that speaks TLS
# only and has the name of the dashboard's Service. Needs a cluster with
# ingress-nginx, plus helm, kubectl and openssl.
#
# Usage: test/e2e/ingress-https.sh <kubectl context>
set -euo pipefail

cd "$(dirname "$0")/../.."
kubectl=(kubectl --context "$1" --namespace gameplane-system)
host=gameplane.test
name=gameplane-web.gameplane-system.svc
work="$(mktemp -d)"

kubectl --context "$1" create namespace gameplane-system --dry-run=client -o yaml | "${kubectl[@]}" apply -f -

openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
  -subj "/CN=${name}" -addext "subjectAltName=DNS:${name}" \
  -keyout "${work}/tls.key" -out "${work}/tls.crt" 2>/dev/null
"${kubectl[@]}" delete secret gameplane-web-test gameplane-ingress-ca --ignore-not-found
"${kubectl[@]}" create secret tls gameplane-web-test --cert="${work}/tls.crt" --key="${work}/tls.key"
"${kubectl[@]}" create secret generic gameplane-ingress-ca --from-file=ca.crt="${work}/tls.crt"
"${kubectl[@]}" apply -f test/e2e/fixtures/ingress-backend.yaml
# The server reads its certificate at the start only, and this one is new.
"${kubectl[@]}" rollout restart deployment/gameplane-web
"${kubectl[@]}" rollout status deployment/gameplane-web --timeout=120s

# render prints the chart's Ingresses for a host, with the given extra values.
render() {
  local host="$1"
  shift
  helm template gameplane charts/gameplane --namespace gameplane-system \
    --set-string image.tag=test,api.accessResetCheckpoint=fresh,api.db.driver=sqlite \
    --set ingress.host="${host}" --set ingress.tls=false \
    --show-only templates/ingress.yaml "$@"
}

# ask prints the status and body the controller gives for one path.
ask() {
  "${kubectl[@]}" exec deployment/gameplane-web -- python3 -c '
import http.client, sys
c = http.client.HTTPConnection("ingress-nginx-controller.ingress-nginx.svc", 80, timeout=10)
c.request("GET", sys.argv[2], headers={"Host": sys.argv[1]})
r = c.getresponse()
print(r.status, r.read(200).decode(errors="replace").strip())
' "${host}" "$1"
}

# expect waits until the answer for a path starts with the wanted text.
expect() {
  local path="$1" want="$2" got=""
  for _ in $(seq 60); do
    got="$(ask "${path}" 2>&1 || true)"
    if [[ "${got}" == "${want}"* ]]; then
      echo "ok: ${path} -> ${got}"
      return
    fi
    sleep 1
  done
  echo "FAIL: ${path} -> ${got}, want ${want}" >&2
  "${kubectl[@]}" get ingress -o yaml >&2
  exit 1
}

# The controller's admission webhook may need a moment after its rollout.
render "${host}" >"${work}/ingress.yaml"
for attempt in $(seq 30); do
  if "${kubectl[@]}" apply -f "${work}/ingress.yaml"; then break; fi
  if [ "${attempt}" -eq 30 ]; then exit 1; fi
  sleep 2
done

echo "--- the chart's defaults"
expect / "200 over TLS: /"
expect /servers/a/files/stream "200 over TLS: /servers/a/files/stream"

verify=(
  --set-string "ingress.annotations.nginx\.ingress\.kubernetes\.io/proxy-ssl-secret=gameplane-system/gameplane-ingress-ca"
  --set-string "ingress.annotations.nginx\.ingress\.kubernetes\.io/proxy-ssl-verify=on"
  --set-string "ingress.annotations.nginx\.ingress\.kubernetes\.io/proxy-ssl-server-name=on"
)
key="ingress.annotations.nginx\.ingress\.kubernetes\.io/proxy-ssl-name"

echo "--- verification refuses a certificate of another name"
render "${host}" "${verify[@]}" --set-string "${key}=somebody-else.example" | "${kubectl[@]}" apply -f -
expect / "502 "

echo "--- verification accepts the dashboard's certificate"
# On a new host name: ingress-nginx does not notice a change of proxy-ssl-name
# alone, and an answer on the old name could come from the old settings.
host=verified.gameplane.test
render "${host}" "${verify[@]}" --set-string "${key}=${name}" | "${kubectl[@]}" apply -f -
expect / "200 over TLS: /"
echo "PASS"
