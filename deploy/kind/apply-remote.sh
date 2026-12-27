#!/usr/bin/env bash
# Apply a manifest from a public site, with retries. Source it, do not run it:
# it calls the caller's `kubectl`, which may be pinned to a context.

# apply_remote_manifest <url>
# A single failed download must not abort a whole bootstrap or test. Applying
# the same manifest again is safe.
apply_remote_manifest() {
    local url="$1" attempt
    for attempt in 1 2 3 4; do
        if kubectl apply -f "${url}"; then
            return 0
        fi
        if [ "${attempt}" -lt 4 ]; then
            echo "  retrying ${url} (attempt ${attempt}/4 failed)" >&2
            sleep $((attempt * 10))
        fi
    done
    echo "could not apply ${url}" >&2
    return 1
}
