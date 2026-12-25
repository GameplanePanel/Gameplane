#!/usr/bin/env python3
"""Write or check the short CRD copy that the chart's crd-apply hook installs.

charts/gameplane/crd-manifests/ holds the same CRDs as
charts/gameplane/charts/gameplane-crds/crds/, with every field description cut
to its first sentence. The descriptions are two thirds of the CRDs' packaged
size, and the packaged chart has to stay under 196,608 bytes to be embedded in
a k3s HelmChart (the 262,144-byte annotation limit after base64). The
gameplane-crds chart keeps the full text.

Usage:
  hack/chart_crd_descriptions.py write <full dir> <short dir>
  hack/chart_crd_descriptions.py check [--allow-full] <full dir> <short dir>

`write` is run by hack/sync-chart-crds.sh (`make manifests`). `check` fails
when a file of the short folder is not the short form of its full file;
--allow-full also accepts an exact copy, as releases up to v0.6.4 shipped.
"""

from __future__ import annotations

import re
import sys
from pathlib import Path

import yaml

# A full stop after one of these does not end a sentence.
ABBREVIATIONS = ("e.g", "i.e", "etc", "vs", "cf")
SENTENCE_END = re.compile(r"[.!?](?=\s|$)")


def first_sentence(text: str) -> str:
    """Return the first sentence of the first paragraph, on one line."""
    # The first paragraph, up to a list if it holds one.
    paragraph = " ".join(re.split(r"\n\s*\n|\n\s*[-*] ", text.strip(), maxsplit=1)[0].split())
    for match in SENTENCE_END.finditer(paragraph):
        head = paragraph[: match.start()]
        if head.count("(") > head.count(")"):
            continue
        if match.group() == "." and head.lower().endswith(ABBREVIATIONS):
            continue
        # A one-word opening such as "Required." says too little alone.
        if " " not in head:
            continue
        return paragraph[: match.end()]
    return paragraph


def shorten(node):
    """Return node with every field description cut to its first sentence.

    A schema property that is itself named description holds a mapping, not a
    string, and is kept whole.
    """
    if isinstance(node, dict):
        return {
            key: first_sentence(value) if key == "description" and isinstance(value, str) else shorten(value)
            for key, value in node.items()
        }
    if isinstance(node, list):
        return [shorten(value) for value in node]
    return node


def render(crd) -> str:
    return yaml.safe_dump(crd, sort_keys=False, explicit_start=True, width=1_000_000, allow_unicode=True)


def names(folder: Path) -> list[str]:
    return sorted(path.name for path in folder.iterdir())


def write(full: Path, short: Path) -> None:
    for stale in short.glob("*.yaml"):
        stale.unlink()
    for name in names(full):
        crd = yaml.safe_load((full / name).read_text(encoding="utf-8"))
        (short / name).write_text(render(shorten(crd)), encoding="utf-8", newline="\n")


def check(full: Path, short: Path, allow_full: bool) -> int:
    if names(full) != names(short):
        print(f"{full} and {short} hold different files", file=sys.stderr)
        return 1
    failed = 0
    for name in names(full):
        crd = yaml.safe_load((full / name).read_text(encoding="utf-8"))
        got = yaml.safe_load((short / name).read_text(encoding="utf-8"))
        if got == shorten(crd) or (allow_full and got == crd):
            continue
        print(f"{short / name} is not the short form of {full / name}", file=sys.stderr)
        failed = 1
    return failed


def main(argv: list[str]) -> int:
    allow_full = "--allow-full" in argv
    args = [arg for arg in argv if arg != "--allow-full"]
    if len(args) != 3 or args[0] not in ("write", "check") or (allow_full and args[0] != "check"):
        print(__doc__, file=sys.stderr)
        return 2
    full, short = Path(args[1]), Path(args[2])
    if args[0] == "write":
        write(full, short)
        return 0
    return check(full, short, allow_full)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
