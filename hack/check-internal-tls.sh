#!/usr/bin/env bash
# check-internal-tls.sh: fail when a connection inside an install could be plain
# HTTP (spec 057 FR-036). Three rules:
#
#   1. No chart template, chart file, chart value, Compose file or default in a
#      Go part names an http:// address, except on the machine itself.
#   2. The web front end listens without TLS on its health port only.
#   3. No Go part opens a listener without TLS, except the lines listed below.
#
# gp-module is not part of an install: its preview runs on an author's machine.
# Submodules are not searched: each repository answers for its own listeners,
# and the internal-tls e2e bucket tries every port of a running install.
set -euo pipefail

cd "$(dirname "$0")/.."

# Every plain listener, as "file: line of code". Say why each one is allowed.
allowed_listeners=(
  # Health ports: one fixed word for the kubelet, nothing else (FR-034).
  'api/cmd/main.go: if err := health.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {'
  'api/cmd/pki.go: if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {'
  # The receiver's health port, and a provider's receiver behind the
  # provider's own TLS proxy. The port of a panel's receiver has TLS.
  'telemetry-receiver/listeners.go: run := l.ListenAndServe'
  # The listener is a TLS one: ServerTLS configures it.
  'agent/internal/archive/server.go: go func() { serveErr <- srv.Serve(ln) }()'
  # A field that says whether an archive worker answers callers, no listener.
  'operator/internal/controller/archive_worker_pods.go: if p.Serve {'
)

# git grep exits 1 when nothing matches, which is the good case here. Assign the
# result to a variable before anything else: a failure then ends the script.
search() {
  local status=0
  git grep "$@" || status=$?
  if [ "${status}" -gt 1 ]; then
    echo "check-internal-tls: git grep failed" >&2
    exit "${status}"
  fi
}

failed=0

charts="$(search -nIE 'http://' -- 'charts' 'deploy/standalone/*.yaml' 'web/nginx.conf.template' \
  ':!charts/tests' ':(exclude,glob)charts/*/tests/**' ':(exclude,glob)charts/**/testdata/**' \
  ':(exclude,glob)charts/**/crds/**' ':!charts/gameplane/crd-manifests' ':(exclude,glob)charts/**/*.md')"
# Go code names a whole address only where it calls one or has a default.
defaults="$(search -nIE '["`]http://[A-Za-z0-9[]' -- '*.go' ':!*_test.go' ':!test' ':!specs' ':!gp-module')"
# A comment may explain that http:// is refused. Addresses on the machine
# itself are taken out one by one: another one on the same line still counts.
addresses="$(printf '%s\n' "${charts}" "${defaults}" |
  { grep -vE '^[^:]+:[0-9]+:[[:space:]]*(#|//|\{\{-? */\*)' || true; } |
  sed -E 's#http://(127\.0\.0\.1|localhost|\[::1\])([^A-Za-z0-9.-]|$)#\2#g' |
  { grep -F 'http://' || true; })"
if [ -n "${addresses}" ]; then
  echo "These lines name a plain http:// address. Connections inside an install use mTLS (docs/security.md):" >&2
  echo "${addresses}" >&2
  failed=1
fi

listens="$(search -hE 'listen[[:space:]]' -- web/nginx.conf.template)"
# One directive per line, wherever it stands.
ports="$(sed 's/#.*//' <<<"${listens}" |
  { grep -oE '(^|[[:space:];{])listen[[:space:]]+[^;]*;?' || true; } |
  { grep -vE 'listen[[:space:]]+(\[::\]:)?(8081|[0-9]+ ssl)[ ;]' || true; })"
if [ -n "${ports}" ]; then
  echo "web/nginx.conf.template listens without TLS on a port that is not its health port:" >&2
  echo "${ports}" >&2
  failed=1
fi

listeners="$(search -nIE '\.ListenAndServe([^T]|$)|\.Serve([^A-Za-z]|$)' -- '*.go' ':!*_test.go' ':!test' ':!specs' ':!gp-module')"
while IFS= read -r found; do
  [ -n "${found}" ] || continue
  # file:line:code, with the code trimmed.
  file="${found%%:*}"
  code="${found#*:*:}"
  code="${code#"${code%%[![:space:]]*}"}"
  ok=0
  for allowed in "${allowed_listeners[@]}"; do
    if [ "${file}: ${code}" = "${allowed}" ]; then ok=1; fi
  done
  if [ "${ok}" -eq 0 ]; then
    echo "This line opens a listener without TLS: ${found}" >&2
    echo "Use pki.Server for its TLS configuration, or list the line in hack/check-internal-tls.sh with a reason." >&2
    failed=1
  fi
done <<<"${listeners}"

[ "${failed}" -eq 0 ] || exit 1
echo "✓ No connection inside an install is plain HTTP"
