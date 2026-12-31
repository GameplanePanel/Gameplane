#!/usr/bin/env bash
# check-api-v1_test.sh: Proof that the "API v1 is not broken" gate
# (hack/check-api-v1.sh) goes red on a v1 break and stays green otherwise.
#
# The gate compares api/docs/openapi.yaml with a baseline. This script never
# touches the repository: it makes paper copies in a temp dir and points the
# gate at them through API_V1_BASELINE_FILE and API_V1_FILE, so no git lookup
# happens.
#
#   Case 1 (must PASS): identical files.
#   Case 2 (must PASS): an added path (an additive change extends v1).
#   Case 3 (must FAIL): a removed path (/healthz).
#   Case 4 (must FAIL): a removed required response property
#                       (items/value of GET /servers/{name}/status, 200).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR/.."
REPO_ROOT="$(pwd)"

CHECK="$REPO_ROOT/hack/check-api-v1.sh"
SRC="$REPO_ROOT/api/docs/openapi.yaml"

tmp="$(mktemp -d)"
cleanup() {
  rm -rf "$tmp"
}
trap cleanup EXIT

# Edit the copy of the spec with a small python3 script. The mode argument
# picks the edit; the input and output are paths in the temp dir.
edit_spec() {
  local mode="$1" in="$2" out="$3"
  python3 -I - "$mode" "$in" "$out" <<'PY'
import copy
import sys
import yaml

mode, src, dst = sys.argv[1], sys.argv[2], sys.argv[3]
with open(src, encoding="utf-8") as f:
    doc = yaml.safe_load(f)


def resolve(node):
    while "$ref" in node:
        target = doc
        for key in node["$ref"][2:].split("/"):
            target = target[key]
        node = target
    return node


if mode == "add-path":
    doc["paths"]["/api-v1-gate-probe"] = {
        "get": {"responses": {"200": {"description": "probe"}}}
    }
elif mode == "remove-path":
    del doc["paths"]["/healthz"]
elif mode == "add-v2":
    # What a route with its own v2 looks like: a second entry, v1 untouched.
    v2 = copy.deepcopy(doc["paths"]["/servers/{name}/status"])
    v2["servers"] = [{"url": "/"}]
    doc["paths"]["/api/v2/servers/{name}/status"] = v2
elif mode == "remove-optional-response-field":
    schema = resolve(doc["paths"]["/shares/{token}"]["get"]["responses"]["200"]["content"]["application/json"]["schema"])
    assert "address" not in schema["required"]
    del schema["properties"]["address"]
elif mode == "remove-request-field":
    schema = resolve(doc["paths"]["/servers/{name}:shares"]["post"]["requestBody"]["content"]["application/json"]["schema"])
    del schema["properties"]["expiresIn"]
elif mode in ("remove-response-field", "remove-v2-response-field"):
    prefix = "/api/v2" if mode == "remove-v2-response-field" else ""
    schema = doc["paths"][prefix + "/servers/{name}/status"]["get"]["responses"]["200"]["content"]["application/json"]["schema"]
    item = schema["items"]
    del item["properties"]["value"]
    item["required"].remove("value")
else:
    sys.exit(f"unknown mode {mode}")

with open(dst, "w", encoding="utf-8") as f:
    yaml.safe_dump(doc, f, sort_keys=False, allow_unicode=True)
PY
}

BASE="$tmp/baseline.yaml"
cp "$SRC" "$BASE"

run_gate() {
  local new="$1" status=0
  API_V1_BASELINE_FILE="$BASE" API_V1_FILE="$new" "$CHECK" || status=$?
  # 1 is a breaking change. Anything else means that the check could not run.
  if ((status > 1)); then
    echo "✗ gate could not run (exit ${status})" >&2
    exit 1
  fi
  return "$status"
}

echo "== Case 1: identical files (expect PASS)"
cp "$SRC" "$tmp/identical.yaml"
if ! run_gate "$tmp/identical.yaml"; then
  echo "✗ gate failed on identical files" >&2
  exit 1
fi
echo "✓ gate passed on identical files"

echo
echo "== Case 2: added path (expect PASS)"
edit_spec add-path "$SRC" "$tmp/added.yaml"
if ! run_gate "$tmp/added.yaml"; then
  echo "✗ gate failed on an added path" >&2
  exit 1
fi
echo "✓ gate passed on an added path"

echo
echo "== Case 3: removed path (expect FAIL)"
edit_spec remove-path "$SRC" "$tmp/removed-path.yaml"
if run_gate "$tmp/removed-path.yaml"; then
  echo "✗ gate passed on a removed path" >&2
  exit 1
fi
echo "✓ gate failed on a removed path"

echo
echo "== Case 4: removed required response field (expect FAIL)"
edit_spec remove-response-field "$SRC" "$tmp/removed-field.yaml"
if run_gate "$tmp/removed-field.yaml"; then
  echo "✗ gate passed on a removed required response field" >&2
  exit 1
fi
echo "✓ gate failed on a removed required response field"

echo
echo "== Case 5: a route gets its own v2 (expect PASS)"
edit_spec add-v2 "$SRC" "$tmp/v2.yaml"
if ! run_gate "$tmp/v2.yaml"; then
  echo "✗ gate failed on a route that got its own v2" >&2
  exit 1
fi
echo "✓ gate passed on a route that got its own v2"

echo
echo "== Case 6: a breaking change to a released v2 (expect FAIL)"
BASE="$tmp/v2.yaml"
edit_spec remove-v2-response-field "$BASE" "$tmp/v2-broken.yaml"
if run_gate "$tmp/v2-broken.yaml"; then
  echo "✗ gate passed on a breaking change to a released v2" >&2
  exit 1
fi
echo "✓ gate failed on a breaking change to a released v2"
BASE="$tmp/baseline.yaml"

case_number=7
for mode in remove-optional-response-field remove-request-field; do
  echo
  echo "== Case ${case_number}: ${mode//-/ } (expect FAIL)"
  edit_spec "$mode" "$SRC" "$tmp/$mode.yaml"
  if run_gate "$tmp/$mode.yaml"; then
    echo "✗ gate passed: $mode" >&2
    exit 1
  fi
  echo "✓ gate failed: $mode"
  case_number=$((case_number + 1))
done

echo
echo "✓ API v1 gate behaves as expected in all cases"
