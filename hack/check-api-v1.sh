#!/usr/bin/env bash
# check-api-v1.sh: Fail when a change breaks a version of the HTTP API.
#
# Purpose:
#   The API is versioned and non-breaking (docs/api-versioning.md). A route that
#   is part of v1 keeps its request and response contract. New behaviour extends
#   v1 (a new path or a new optional field); a change v1 cannot carry is added
#   in a v2 of that route and v1 stays as it was. A route with its own v2 is in the
#   file as /api/v2/<route>, so that version is protected the same way, and the
#   next breaking change to it needs a v3.
#
# Check:
#   api/docs/openapi.yaml is compared with the baseline using oasdiff's breaking
#   rules; any ERR-level change fails. hack/check-api-v1-severity.txt raises the
#   removals that oasdiff only reports as warnings or notes: a client can use any
#   documented field, and a deprecated one is still part of v1. Changes listed in
#   api/docs/v1-allowed-breaks.txt (when that file exists) are ignored.
#
#   The baseline is the same file at the newest released tag vX.Y.Z (no
#   pre-release suffix). While that tag is v0.7.0 or older, the baseline is the
#   file at $BASE_SHA instead: v0.7.0's own openapi.yaml was incomplete.
#
# Environment:
#   BASE_SHA              baseline commit or ref (default origin/master). CI passes the
#                         pull request base sha, or the previous head on push.
#   API_V1_BASELINE_FILE  baseline file to use; skips the git lookup (used by
#                         hack/check-api-v1_test.sh).
#   API_V1_FILE           file to check (default api/docs/openapi.yaml).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR/.."

OASDIFF_VERSION="v1.46.0"
OASDIFF_PKG="github.com/oasdiff/oasdiff@${OASDIFF_VERSION}"
OPENAPI_PATH="api/docs/openapi.yaml"
ALLOWED_BREAKS="api/docs/v1-allowed-breaks.txt"
LAST_TAG_WITH_INCOMPLETE_FILE="v0.7.0"
DOCS_LINK="docs/api-versioning.md"

NEW_FILE="${API_V1_FILE:-$OPENAPI_PATH}"
BASE_FILE="${API_V1_BASELINE_FILE:-}"
BASE_REF="${BASE_SHA:-origin/master}"

tmp="$(mktemp -d)"
cleanup() {
  rm -rf "$tmp"
}
trap cleanup EXIT

die() {
  echo "✗ $*" >&2
  exit 2
}

# version_gt A B: true when semver-like tag A is newer than B.
version_gt() {
  [[ "$1" != "$2" && "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -n1)" == "$1" ]]
}

# commit_of REF: print the commit REF names, fetching it (shallow) when it is not local.
commit_of() {
  local ref="$1" sha
  if sha="$(git rev-parse --verify --quiet "${ref}^{commit}")"; then
    printf '%s\n' "$sha"
    return 0
  fi
  # The remote names the branch without the "origin/" of the local ref.
  git fetch --quiet --no-tags --depth=1 origin "${ref#origin/}" >/dev/null 2>&1 \
    || die "could not fetch ${ref} from origin"
  sha="$(git rev-parse --verify --quiet 'FETCH_HEAD^{commit}')" \
    || die "fetched ${ref} is not a commit"
  printf '%s\n' "$sha"
}

# baseline_source: decide which commit the baseline file is read from.
baseline_source() {
  local refs tags newest
  refs="$(git ls-remote --tags --refs origin)" \
    || die "git ls-remote --tags origin failed; cannot find the newest release tag"
  tags="$(printf '%s\n' "$refs" | sed -n 's#.*refs/tags/\(v[0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)$#\1#p' | sort -V)"
  newest="$(printf '%s\n' "$tags" | tail -n1)"
  if [[ -n "$newest" ]] && version_gt "$newest" "$LAST_TAG_WITH_INCOMPLETE_FILE"; then
    printf 'tag %s\n' "$newest"
  else
    printf 'base %s\n' "$BASE_REF"
  fi
}

if [[ -n "$BASE_FILE" ]]; then
  [[ -f "$BASE_FILE" ]] || die "API_V1_BASELINE_FILE ${BASE_FILE} does not exist"
else
  baseline="$(baseline_source)"
  read -r kind ref <<<"$baseline"
  if [[ "$kind" == "tag" ]]; then
    echo "API v1 baseline: release ${ref}"
    sha="$(commit_of "refs/tags/${ref}")"
  else
    echo "API v1 baseline: ${ref} (newest release tag is ${LAST_TAG_WITH_INCOMPLETE_FILE} or older)"
    sha="$(commit_of "$ref")"
  fi
  BASE_FILE="$tmp/openapi-baseline.yaml"
  git show "${sha}:${OPENAPI_PATH}" > "$BASE_FILE" \
    || die "could not read ${OPENAPI_PATH} at ${sha}"
  [[ -s "$BASE_FILE" ]] || die "${OPENAPI_PATH} at ${sha} is empty"
fi

[[ -f "$NEW_FILE" ]] || die "${NEW_FILE} does not exist"

oasdiff=(go run "$OASDIFF_PKG")
"${oasdiff[@]}" --version >/dev/null || die "could not run oasdiff ${OASDIFF_VERSION}"

breaking_args=(breaking "$BASE_FILE" "$NEW_FILE" --fail-on ERR --color never
  --severity-levels "$SCRIPT_DIR/check-api-v1-severity.txt")
if [[ -f "$ALLOWED_BREAKS" ]]; then
  breaking_args+=(--err-ignore "$ALLOWED_BREAKS")
fi

status=0
"${oasdiff[@]}" "${breaking_args[@]}" || status=$?
# `go run` exits 1 whatever the program's own code was, so a file that oasdiff
# cannot read is told apart by asking it for a report that never fails.
if ((status != 0)); then
  "${oasdiff[@]}" breaking "$BASE_FILE" "$NEW_FILE" >/dev/null || die "oasdiff could not compare the two files"
  cat >&2 <<EOF

✗ The API is broken: this change removes or alters a route or field that clients use.
  Keep that version as it was. Give the route a v2 instead, or a v3 if it already has its own v2.
  See ${DOCS_LINK}
EOF
  exit 1
fi

echo "✓ API v1 is not broken"
