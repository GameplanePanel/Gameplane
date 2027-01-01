#!/usr/bin/env bash
# with-panel.sh: run a Node command that calls the panel of a cluster over HTTPS.
#
# Usage: hack/with-panel.sh [--context NAME] [--namespace NAME] [--forward PORT] <command>...
#
# The panel's certificate comes from the install's own authority (spec 057).
# This script reads that authority from the cluster and hands it to Node, so
# the command verifies the panel instead of skipping the check. With --forward
# it also opens a port-forward to the panel for as long as the command runs and
# sets GAMEPLANE_API_URL to it.
set -euo pipefail

usage() {
	echo "usage: hack/with-panel.sh [--context NAME] [--namespace NAME] [--forward PORT] <command>..." >&2
	exit 2
}

kubectl=(kubectl)
namespace=gameplane-system
port=""
while [ "$#" -gt 0 ]; do
	case "$1" in
		--context) kubectl+=(--context "${2:?--context needs a name}"); shift 2 ;;
		--namespace) namespace="${2:?--namespace needs a name}"; shift 2 ;;
		--forward) port="${2:?--forward needs a port}"; shift 2 ;;
		--*) usage ;;
		*) break ;;
	esac
done
[ "$#" -gt 0 ] || usage
kubectl+=(--namespace "$namespace")

# Only the authority's public certificate is kept here, never a key.
cache="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/web/node_modules/.cache/gameplane"
mkdir -p "$cache"
authority="$("${kubectl[@]}" get configmap gameplane-ca-bundle -o jsonpath='{.data.ca\.crt}')"
[ -n "$authority" ] || { echo "gameplane-ca-bundle in $namespace holds no certificate" >&2; exit 1; }
printf '%s\n' "$authority" >"$cache/ca.crt"
export NODE_EXTRA_CA_CERTS="$cache/ca.crt"

if [ -n "$port" ]; then
	# An install without the web front end serves HTTPS from the API itself.
	service=gameplane-web
	"${kubectl[@]}" get service "$service" >/dev/null 2>&1 || service=gameplane-api
	"${kubectl[@]}" port-forward "service/$service" "$port:443" >"$cache/forward.log" 2>&1 &
	forward=$!
	trap 'kill "$forward" 2>/dev/null || true' EXIT
	for _ in $(seq 60); do
		grep -q '^Forwarding from' "$cache/forward.log" && break
		kill -0 "$forward" 2>/dev/null || { cat "$cache/forward.log" >&2; exit 1; }
		sleep 0.5
	done
	export GAMEPLANE_API_URL="https://localhost:$port"
	echo "panel: $GAMEPLANE_API_URL (service/$service in $namespace)"
fi

"$@"
