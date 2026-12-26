"""Writes the monthly scalability run into docs/scalability.md.

Reads the result.json of test/e2e/cmd/scale-bench and replaces the text between the two
`monthly-run` markers of the page. Everything else on the page stays as it is. A run with a
failed or incomplete step is refused, so the page only ever shows clean measurements. Python
stdlib only. Used by .github/workflows/scalability.yaml.

  scalability_docs.py RESULT_JSON --commit SHA --run-url URL [--doc FILE]
"""

import argparse
import json
import re
from pathlib import Path


ROOT = Path(__file__).resolve().parent.parent
START, END = "<!-- monthly-run:start -->", "<!-- monthly-run:end -->"
MIB = 1 << 20
# Kubernetes shortens a memory quantity to the largest unit that keeps it whole.
UNITS = {"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30}
CONTROLLER = "gameserver"
SERVER_LIST, SERVER_PAGE = "GET /fleet/servers", "GET /servers/{name}"


def table(header, rows):
    lines = [header, ["---"] * len(header), *rows]
    return ["| " + " | ".join(line) + " |" for line in lines]


def load(process):
    return f"{process['cpuCores']:.2f} / {process['maxRSSBytes'] / MIB:.0f} MiB"


def gigabytes(quantity):
    return int(quantity[:-2]) * UNITS[quantity[-2:]] / (1 << 30)


def route(step, name):
    found = next((item for item in step["routes"] if item["route"] == name), None)
    if found is None:
        raise ValueError(f"no measurement of {name} at {step['n']} servers")
    return found


def latency(step, name):
    millis = route(step, name)["ms"]
    return f"{millis['p50']:.0f} / {millis['p95']:.0f} ms"


def check(result):
    """Refuses a result that is not a clean, complete measurement."""
    problems = list(result.get("errors") or [])
    for step in result["steps"]:
        problems += [f"{step['n']} servers: {error}" for error in step.get("errors") or []]
        if step["failed"]:
            problems.append(f"{step['n']} servers: the step failed")
        elif not (step.get("restart") or {}).get("drained"):
            problems.append(f"{step['n']} servers: the operator had not caught up after its restart")
    if not result["steps"]:
        problems.append("no steps")
    if problems:
        raise ValueError("not a clean run: " + "; ".join(problems))


def render(result, commit, run_url):
    check(result)
    node = result["nodes"][0]
    operator, api = [], []
    for step in result["steps"]:
        size, metrics = str(step["n"]), step["metrics"]
        busy = next(item["busyShare"] for item in metrics["controllers"] if item["name"] == CONTROLLER)
        operator.append([size, f"{busy:.2f}", load(metrics["operator"]),
                         f"{step['singleOps']['createToRunningSeconds']['p50']:.0f} s",
                         f"{step['restart']['drainSeconds']:.0f} s"])
        api.append([size, latency(step, SERVER_LIST), latency(step, SERVER_PAGE), load(metrics["api"])])
    return "\n".join([
        f"Last run: {result['date'][:10]}, commit `{commit[:8]}`, Kubernetes {result['kubernetesVersion']}, "
        f"{node['cpu']} CPUs and {gigabytes(node['memory']):.0f} GB memory ([run]({run_url})).",
        "",
        *table(["Servers", "Workers busy, of 8", "Operator CPU / memory", "One new server to `Running`, median",
                "Operator restart until caught up"], operator),
        "",
        *table(["Servers", "Server list, p50 / p95", "One server's page, p50 / p95", "API CPU / memory"], api),
    ])


def replace(page, text):
    if page.count(START) != 1 or page.count(END) != 1:
        raise ValueError(f"the page must hold {START} and {END} once each")
    return re.sub(re.escape(START) + ".*?" + re.escape(END), lambda _: f"{START}\n{text}\n{END}", page, flags=re.S)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("result", type=Path)
    parser.add_argument("--commit", required=True)
    parser.add_argument("--run-url", required=True)
    parser.add_argument("--doc", type=Path, default=ROOT / "docs/scalability.md")
    args = parser.parse_args(argv)
    result = json.loads(args.result.read_text(encoding="utf-8"))
    page = replace(args.doc.read_text(encoding="utf-8"), render(result, args.commit, args.run_url))
    args.doc.write_text(page, encoding="utf-8")


if __name__ == "__main__":
    main()
