"""Check how a checkout and the official release archive select component images."""
import argparse
from pathlib import Path
import subprocess
import tempfile


CHART = Path(__file__).resolve().parents[1] / "gameplane"
DEFAULT_REGISTRY = "ghcr.io/gameplanepanel/gameplane"
SOURCE_ERROR = "This source chart requires an explicit image.tag"


def render(chart, *flags, expect_source_error=False):
    args = ["helm", "template", "gameplane", str(chart), "--namespace", "gameplane-system",
            "--kube-version", "1.34.0", *flags]
    result = subprocess.run(args, text=True, capture_output=True, check=False)
    if expect_source_error:
        assert result.returncode != 0 and SOURCE_ERROR in result.stderr, result.stderr
    elif result.returncode != 0:
        raise RuntimeError(result.stderr)
    return result.stdout


def check_images(manifests, registry, tag, agent=None):
    images = {line.strip().removeprefix("image:").strip().strip("\"'")
              for line in manifests.splitlines() if line.strip().startswith("image:")}
    for component in ("operator", "api", "web"):
        reference = f"{registry}/{component}:{tag}"
        assert reference in images, f"expected {reference} among {sorted(images)}"
    agent = agent or f"{registry}/agent:{tag}"
    assert f"--agent-image={agent}" in manifests, f"expected agent {agent}"


def check_checkout():
    render(CHART, expect_source_error=True)
    render(CHART, "--set-string", "image.tag=", expect_source_error=True)
    registry, tag = "registry.example/gameplane", "checkout-123"
    agent = "registry.example/custom-agent:123"
    manifests = render(CHART, "--set-string", f"image.registry={registry},image.tag={tag}",
                       "--set-string", f"operator.agentImage={agent}")
    check_images(manifests, registry, tag, agent)
    render(CHART, "--set", "operator.enabled=false,api.enabled=false,web.enabled=false")

    # Packing a development checkout must retain the same requirement.
    with tempfile.TemporaryDirectory() as out:
        subprocess.run(["helm", "package", str(CHART), "--destination", out], check=True)
        archive, = Path(out).glob("*.tgz")
        render(archive, expect_source_error=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--release-chart", type=Path)
    parser.add_argument("--release-version")
    args = parser.parse_args()
    if bool(args.release_chart) != bool(args.release_version):
        parser.error("--release-chart and --release-version must be supplied together")
    if args.release_chart:
        check_images(render(args.release_chart), DEFAULT_REGISTRY, args.release_version)
        check_images(render(args.release_chart, "--set-string", "image.tag=edge"), DEFAULT_REGISTRY, "edge")
    else:
        check_checkout()


if __name__ == "__main__":
    main()
