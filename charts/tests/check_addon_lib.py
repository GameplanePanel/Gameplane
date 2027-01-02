"""CI-only checks for the shared add-on library chart (spec 058).

Renders charts/tests/testdata/addon-sample, a minimal chart that uses every
template of charts/gameplane-lib, without a cluster: each preflight refusal,
the main.* values that stand in for the install record, the image rules and
the presence record.
"""
import contextlib
from pathlib import Path
import shutil
import subprocess
import tempfile

import yaml

from install_values import install_values

ROOT = Path(__file__).resolve().parents[2]
CHARTS = ROOT / "charts"
SAMPLE = Path("tests") / "testdata" / "addon-sample"
DIGEST = "sha256:" + "a" * 64
# Every chart carries the version of the main chart (check_chart_versions).
VERSION = yaml.safe_load((CHARTS / "gameplane" / "Chart.yaml").read_text(encoding="utf-8"))["version"]
MAJOR, MINOR = (int(part) for part in VERSION.split(".")[:2])


def main_values(**overrides):
    main = {
        "version": VERSION, "gamesNamespaces": "gameplane-games,more-games", "networkPolicies": True,
        "apiEnabled": True, "operatorEnabled": True, "standalone": False,
    }
    main.update(overrides)
    return main


def base(**overrides):
    values = {"main": main_values(), "image": {"registry": "registry.example/gameplane"}}
    values.update(overrides)
    return values


def render(chart, values, failure=None, release="gameplane-sample", namespace="gameplane-system"):
    """Return rendered objects, or assert the expected Helm failure."""
    with tempfile.TemporaryDirectory() as directory:
        values_path = Path(directory) / "values.yaml"
        values_path.write_text(yaml.safe_dump(values), encoding="utf-8")
        result = subprocess.run(
            ["helm", "template", release, str(chart), "--namespace", namespace, "--values", str(values_path)],
            capture_output=True, text=True, check=False,
        )
    if failure:
        assert result.returncode != 0, f"rendered although it must fail with: {failure}"
        assert failure in result.stderr, result.stderr
        return []
    assert result.returncode == 0, result.stderr
    return [obj for obj in yaml.safe_load_all(result.stdout) if obj]


def beside(chart, objects, values=None, **options):
    """Return the objects of a rendered main chart plus those of the add-on chart installed beside it."""
    return objects + render(chart, {**install_values(objects), **(values or {})}, **options)


def one(objects, kind, name):
    matching = [obj for obj in objects if obj["kind"] == kind and obj["metadata"]["name"] == name]
    assert len(matching) == 1, (kind, name, len(matching))
    return matching[0]


def container(objects):
    return one(objects, "Deployment", "gameplane-sample")["spec"]["template"]["spec"]["containers"][0]


def check_presence(chart):
    objects = render(chart, base(presence={"port": 2222, "local": True, "publicAddress": "sftp.example.org"}))
    record = one(objects, "ConfigMap", "gameplane-addon-sample")
    assert record["metadata"]["namespace"] == "gameplane-system"
    assert record["metadata"]["labels"]["gameplane.local/addon"] == "sample"
    assert record["metadata"]["labels"]["app.kubernetes.io/instance"] == "gameplane-sample"
    assert record["metadata"]["labels"]["app.kubernetes.io/managed-by"] == "Helm"
    # Every value is a string: the readers decode a map of strings.
    assert record["data"] == {
        "version": VERSION, "schema": "1", "port": "2222", "local": "true", "publicAddress": "sftp.example.org",
    }, record["data"]
    assert "helm.sh/resource-policy" not in record["metadata"].get("annotations", {}), "the record must go with helm uninstall"

    plain = one(render(chart, base()), "ConfigMap", "gameplane-addon-sample")
    assert plain["data"] == {"version": VERSION, "schema": "1"}, plain["data"]

    render(chart, base(presence={"version": "9.9.9"}), failure='key "version" is set by the library')
    render(chart, base(presence={"schema": "2"}), failure='key "schema" is set by the library')


def check_install_values(chart):
    objects = render(chart, base())
    annotations = one(objects, "Deployment", "gameplane-sample")["metadata"]["annotations"]
    assert annotations["test/games-namespaces"] == "gameplane-games,more-games"
    assert annotations["test/network-policies"] == "true"
    off = render(chart, base(main=main_values(networkPolicies=False)))
    assert one(off, "Deployment", "gameplane-sample")["metadata"]["annotations"]["test/network-policies"] == "false"


def check_preflight(chart):
    render(chart, base(), release="sftp",
           failure='gameplane-sample must be installed under the release name "gameplane-sample", not "sftp"')
    render(chart, base(), release="sftp", failure=f"Run: helm install gameplane-sample oci://ghcr.io/gameplanepanel/charts/gameplane-sample --version {VERSION}")

    # Without a cluster nothing describes the main install: every missing value is named at once.
    render(chart, {"image": {"registry": "registry.example/gameplane"}}, failure=(
        "these values must describe it: main.version, main.gamesNamespaces, main.networkPolicies, "
        "main.apiEnabled, main.operatorEnabled, main.standalone."
    ))
    partial = main_values()
    del partial["standalone"]
    del partial["gamesNamespaces"]
    render(chart, base(main=partial), failure="these values must describe it: main.gamesNamespaces, main.standalone.")
    # A boolean given as text is not a boolean.
    render(chart, base(main=main_values(apiEnabled="yes")), failure="these values must describe it: main.apiEnabled.")

    render(chart, base(main=main_values(version=f"{MAJOR}.{MINOR + 1}.0")), failure="an add-on must have the same minor version as the main chart")
    render(chart, base(main=main_values(version=f"{MAJOR + 1}.{MINOR}.3")), failure=f'which is at version "{MAJOR + 1}.{MINOR}.3"')
    render(chart, base(main=main_values(version="edge")), failure="an add-on must have the same minor version as the main chart")
    # A main chart with a newer patch version is fine, and a leading v does not matter.
    render(chart, base(main=main_values(version=f"{MAJOR}.{MINOR}.9")))
    render(chart, base(main=main_values(version=f"v{VERSION}")))
    # The main chart goes first: "-0" is older than every release of this minor version.
    render(chart, base(main=main_values(version=f"{MAJOR}.{MINOR}.0-0")), failure="Upgrade the main chart first")

    render(chart, base(main=main_values(apiEnabled=False), requires=["apiEnabled"]), failure="needs the Gameplane API")
    render(chart, base(main=main_values(operatorEnabled=False), requires=["operatorEnabled"]), failure="needs the Gameplane operator")
    render(chart, base(main=main_values(standalone=True), requires=["notStandalone"]), failure="cannot run with a standalone panel")
    # Without the requirement the same installs are accepted.
    render(chart, base(main=main_values(apiEnabled=False, operatorEnabled=False, standalone=True)))
    render(chart, base(requires=["apiEnabled", "operatorEnabled", "notStandalone"]))
    render(chart, base(requires=["gateway"]), failure='unknown preflight requirement "gateway"')


def check_images(chart):
    assert container(render(chart, base()))["image"] == f"registry.example/gameplane/sample:{VERSION}"
    assert container(render(chart, base()))["imagePullPolicy"] == "IfNotPresent"
    tagged = base(image={"registry": "registry.example/gameplane", "tag": "dev", "pullPolicy": "Never"})
    assert container(render(chart, tagged))["image"] == "registry.example/gameplane/sample:dev"
    assert container(render(chart, tagged))["imagePullPolicy"] == "Never"
    pinned = base(image={"registry": "registry.example/gameplane", "tag": "dev", "digests": {"sample": DIGEST}})
    assert container(render(chart, pinned))["image"] == f"registry.example/gameplane/sample@{DIGEST}"
    render(chart, base(image={"registry": "registry.example/gameplane", "digests": {"sample": "sha256:abc"}}),
           failure="image.digests.sample must be sha256:<64 hex characters>")
    assert "imagePullSecrets" not in one(render(chart, base()), "Deployment", "gameplane-sample")["spec"]["template"]["spec"]
    private = base(image={"registry": "registry.example/gameplane", "pullSecrets": [{"name": "own"}]})
    assert one(render(chart, private), "Deployment", "gameplane-sample")["spec"]["template"]["spec"]["imagePullSecrets"] == [{"name": "own"}]
    override = base(imageOverride="mirror.example/custom:1", image={"registry": "", "digests": {"sample": DIGEST}})
    assert container(render(chart, override))["image"] == "mirror.example/custom:1"
    render(chart, {"main": main_values()}, failure="image.registry is required for a render without a cluster")


def check_security(chart):
    spec = one(render(chart, base()), "Deployment", "gameplane-sample")["spec"]["template"]["spec"]
    assert spec["securityContext"] == {"runAsNonRoot": True, "runAsUser": 65532, "seccompProfile": {"type": "RuntimeDefault"}}
    assert spec["containers"][0]["securityContext"] == {
        "allowPrivilegeEscalation": False, "readOnlyRootFilesystem": True, "capabilities": {"drop": ["ALL"]},
    }


def check_chart_versions():
    """FR-024: every chart of charts/ carries the version of the main chart."""
    main = yaml.safe_load((CHARTS / "gameplane" / "Chart.yaml").read_text(encoding="utf-8"))
    paths = sorted(CHARTS.glob("*/Chart.yaml")) + [CHARTS / SAMPLE / "Chart.yaml"]
    assert CHARTS / "gameplane-lib" / "Chart.yaml" in paths, paths
    for path in paths:
        chart = yaml.safe_load(path.read_text(encoding="utf-8"))
        assert chart["version"] == main["version"], (str(path), chart["version"], main["version"])
        assert chart["appVersion"] == main["appVersion"], (str(path), chart["appVersion"], main["appVersion"])
    assert yaml.safe_load((CHARTS / "gameplane-lib" / "Chart.yaml").read_text(encoding="utf-8"))["type"] == "library"


@contextlib.contextmanager
def built(relative):
    """Yield a copy of the chart at charts/<relative> with its dependencies built."""
    with tempfile.TemporaryDirectory() as directory:
        # The dependency build writes into the chart folder, so it runs on a copy.
        charts = Path(directory) / "charts"
        shutil.copytree(CHARTS, charts)
        chart = charts / relative
        subprocess.run(["helm", "dependency", "build", str(chart)], check=True, capture_output=True, text=True)
        yield chart


def main():
    check_chart_versions()
    with built(SAMPLE) as chart:
        check_presence(chart)
        check_install_values(chart)
        check_preflight(chart)
        check_images(chart)
        check_security(chart)
    print("add-on library chart checks passed")


if __name__ == "__main__":
    main()
