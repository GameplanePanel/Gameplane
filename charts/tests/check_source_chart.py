"""Check how a checkout and the official release archive select component images."""
import argparse
from pathlib import Path
import subprocess
import tempfile

import yaml


CHART = Path(__file__).resolve().parents[1] / "gameplane"
DEFAULT_REGISTRY = "ghcr.io/gameplanepanel/gameplane"
DYNAMIC_COMPONENTS = {"agent", "sentinel", "capture-sidecar", "tunnel-frp", "tunnel-tailscale", "tunnel-playit"}


def render(chart, *flags):
    args = ["helm", "template", "gameplane", str(chart), "--namespace", "gameplane-system",
            "--kube-version", "1.34.0", "--set-string", "api.accessResetCheckpoint=fresh", *flags]
    result = subprocess.run(args, text=True, capture_output=True, check=False)
    if result.returncode != 0:
        raise RuntimeError(result.stderr)
    return result.stdout


def check_images(manifests, registry, tag, policy, agent=None):
    policies = {c["image"]: c.get("imagePullPolicy") for obj in yaml.safe_load_all(manifests)
                if obj and obj["kind"] in ("Deployment", "Job")
                for c in obj["spec"]["template"]["spec"]["containers"]}
    for component in ("operator", "api", "web"):
        reference = f"{registry}/{component}:{tag}"
        assert policies.get(reference) == policy, (reference, policies)
    agent = agent or f"{registry}/agent:{tag}"
    assert f"--agent-image={agent}" in manifests, f"expected agent {agent}"
    return policies


def always_pull_images(manifests):
    return {line.strip().removeprefix("- --always-pull-image=") for line in manifests.splitlines()
            if line.strip().startswith("- --always-pull-image=")}


def check_checkout():
    manifests = render(CHART)
    check_images(manifests, DEFAULT_REGISTRY, "edge", "Always")
    assert "--update-channel=edge" in manifests
    assert always_pull_images(manifests) == {f"{DEFAULT_REGISTRY}/{name}:edge" for name in DYNAMIC_COMPONENTS}

    # Explicit component overrides keep the configured policy, even on a checkout.
    custom = "registry.example/pinned:123"
    manifests = render(CHART, "--set-string", f"image.tag=,image.pullPolicy=Never,operator.agentImage={custom}",
                       "--set", "sftp.enabled=true,mcpServer.enabled=true",
                       "--set-string", f"sftp.image={custom}")
    policies = check_images(manifests, DEFAULT_REGISTRY, "edge", "Always", custom)
    assert policies[custom] == "Never"
    assert policies[f"{DEFAULT_REGISTRY}/mcp-server:edge"] == "Always"
    # The telemetry receiver is an add-on chart (spec 058): its checkout image
    # and pull policy are checked in check_addon_telemetry_receiver.py.
    assert "--agent-image-pull-policy=Never" in manifests
    assert always_pull_images(manifests) == {f"{DEFAULT_REGISTRY}/{name}:edge" for name in DYNAMIC_COMPONENTS - {"agent"}}

    registry, tag = "registry.example/gameplane", "checkout-123"
    agent = "registry.example/custom-agent:123"
    manifests = render(CHART, "--set-string", f"image.registry={registry},image.tag={tag}",
                       "--set-string", f"operator.agentImage={agent}")
    check_images(manifests, registry, tag, "IfNotPresent", agent)
    assert "--update-channel=stable" in manifests
    assert not always_pull_images(manifests)
    render(CHART, "--set", "operator.enabled=false,api.enabled=false,web.enabled=false")

    # Packaging alone does not make a checkout an official release.
    with tempfile.TemporaryDirectory() as out:
        subprocess.run(["helm", "package", str(CHART), "--destination", out], check=True)
        archive, = Path(out).glob("*.tgz")
        check_images(render(archive), DEFAULT_REGISTRY, "edge", "Always")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--release-chart", type=Path)
    parser.add_argument("--release-version")
    args = parser.parse_args()
    if bool(args.release_chart) != bool(args.release_version):
        parser.error("--release-chart and --release-version must be supplied together")
    if args.release_chart:
        manifests = render(args.release_chart)
        check_images(manifests, DEFAULT_REGISTRY, args.release_version, "IfNotPresent")
        assert not always_pull_images(manifests)
        check_images(render(args.release_chart, "--set-string", "image.tag=edge"), DEFAULT_REGISTRY, "edge", "IfNotPresent")
    else:
        check_checkout()


if __name__ == "__main__":
    main()
