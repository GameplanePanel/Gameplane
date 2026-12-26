#!/bin/sh
# Run by the nginx image entrypoint before nginx starts: waits for the web
# front end's certificate, then leaves a watcher behind that reloads nginx when
# the files change (spec 057). A reload keeps open connections: they finish on
# the old workers.
set -eu

dir="$PKI_DIR"
wait_seconds="${CERT_WAIT_SECONDS:-60}"
check_seconds="${CERT_CHECK_SECONDS:-15}"

missing() {
  for file in tls.crt tls.key ca.crt; do
    [ -s "$dir/$file" ] || { echo "$dir/$file"; return; }
  done
}

state() {
  cat "$dir/tls.crt" "$dir/tls.key" "$dir/ca.crt" 2>/dev/null | sha256sum
}

waited=0
while [ -n "$(missing)" ]; do
  if [ "$waited" -ge "$wait_seconds" ]; then
    echo "30-cert-reload.sh: no certificate after ${wait_seconds}s: $(missing) is missing or empty" >&2
    exit 1
  fi
  sleep 1
  waited=$((waited + 1))
done

# The entrypoint replaces itself with nginx next; this loop lives on beside it.
# A certificate nginx refuses is tried again at the next check, and the workers
# keep the one they have.
(
  loaded="$(state)"
  while sleep "$check_seconds"; do
    [ -z "$(missing)" ] || continue
    current="$(state)"
    [ "$current" != "$loaded" ] || continue
    if nginx -t -q && nginx -s reload; then
      loaded="$current"
      echo "30-cert-reload.sh: certificate changed, nginx reloaded"
    else
      echo "30-cert-reload.sh: the changed certificate was not loaded, trying again" >&2
    fi
  done
) &
