"""CI-only checks for the split into add-on charts (spec 058).

Two parts of the main chart guard an upgrade across the split: the refusal of
the settings that used to turn an optional feature on, and the hand-over step
that gives a feature's data to its add-on release. The step resolves its list
against the cluster when the chart renders, so a render here can only show
that nothing is created without one; what it does to real objects is covered
by the end-to-end upgrade tests.
"""
import re

from check_argocd import objects as argocd_objects
from check_argocd import render as argocd_render
from check_gateway import CHART, render

ADDONS = {
    "gameplane-dns", "gameplane-sftp", "gameplane-mcp-server", "gameplane-audit-syslog-bridge",
    "gameplane-telemetry-receiver", "gameplane-monitoring", "gameplane-node-diagnostics",
}
# Only objects that hold data or an identity are handed over; workloads and
# roles are created again by the add-on (contracts/handover.md).
KINDS = {"PersistentVolumeClaim", "Secret", "ConfigMap", "Service", "Namespace"}


def nested(path, value):
    for key in reversed(path.split(".")):
        value = {key: value}
    return value


def old_settings():
    """Return {dotted setting: add-on chart} from the chart's own list."""
    text = (CHART / "templates" / "_split.tpl").read_text(encoding="utf-8")
    body = re.search(r'define "gameplane\.oldSettings" -}}\n(.*?)\n{{- end -}}', text, re.S).group(1)
    settings = dict(line.split() for line in body.splitlines())
    assert settings, "no old setting is refused"
    assert set(settings.values()) <= ADDONS, settings
    return settings


def check_refusal():
    settings = old_settings()
    for setting, chart in settings.items():
        command = f"helm install {chart} oci://ghcr.io/gameplanepanel/charts/{chart} --version "
        for upgrade in (False, True):
            render(nested(setting, True), failure=f"{setting}=true\n    {command}", upgrade=upgrade)
        render(nested(setting, True), failure="docs/upgrades/split-charts.md", namespace="panel")
        render(nested(setting, True), failure=" -n panel", namespace="panel")
        # --set-string and values files written by hand carry the string.
        render(nested(setting, "true"), failure=f"{setting}=true")
        # --reuse-values keeps a stale false in every upgraded install.
        for stale in (False, "false", None):
            render(nested(setting, stale), upgrade=True)
        # The rest of an old block without its switch is not an error either.
        render(nested(setting.rsplit(".", 1)[0], {"replicas": 1}), upgrade=True)
    if len(settings) > 1:
        merged = {}
        for setting in settings:
            layer = nested(setting, True)
            target = merged
            while True:
                key, value = next(iter(layer.items()))
                if key not in target or not isinstance(value, dict):
                    target[key] = value
                    break
                target, layer = target[key], value
        # One failure names every setting, so one upgrade attempt is enough.
        for setting in settings:
            render(merged, failure=f"{setting}=true")


def check_list():
    lines = [line.split() for line in (CHART / "files" / "handover.list").read_text(encoding="utf-8").splitlines()
             if line.strip() and not line.startswith("#")]
    assert lines, "the hand-over list is empty"
    for fields in lines:
        assert len(fields) == 3, fields
        kind, name, addon = fields
        assert kind in KINDS, fields
        assert addon in ADDONS, fields
        # The names the hook fills in: the namespace of the shared credentials and the one of node captures.
        name = re.sub(r"^\$controlPlaneNamespace(?=-)", "panel-credentials", name)
        name = re.sub(r"^\$diagnosticsNamespace$", "gameplane-diagnostics", name)
        assert re.fullmatch(r"[a-z0-9]([-a-z0-9]*[a-z0-9])?", name), fields
    assert len({(kind, name) for kind, name, _ in lines}) == len(lines), "an object is listed twice"
    # An add-on with a line here must also be refused as an old setting,
    # or its objects would be handed over while the feature stays in the chart.
    assert {addon for _, _, addon in lines} <= set(old_settings().values()), lines


def check_hook():
    # Without a cluster nothing exists, so neither an install nor an upgrade
    # renders the step: `helm template` users get no stray Job. Argo CD's
    # profile has its own, see check_argocd_hook.
    for upgrade in (False, True):
        names = [obj["metadata"]["name"] for obj in render(upgrade=upgrade)]
        assert not [name for name in names if "handover" in name], names
    text = (CHART / "templates" / "handover-hook.yaml").read_text(encoding="utf-8")
    assert '"helm.sh/hook" "pre-upgrade"' in text and "pre-install" not in text, "the step runs on upgrade only"
    assert "{{- if .Release.IsUpgrade }}" in text
    # It may read and annotate the listed objects, nothing else.
    assert re.findall(r"verbs: \[(.*?)\]", text) == ['"get", "patch"'], "hand-over permissions grew"
    assert "resourceNames:" in text
    assert '"annotate" "--overwrite"' in text, "the step only annotates"


def check_argocd_hook():
    """Argo CD prunes what leaves the chart, so its profile marks the objects before each sync."""
    listed = [line.split() for line in (CHART / "files" / "handover.list").read_text(encoding="utf-8").splitlines()
              if line.strip() and not line.startswith("#")]
    hooks = [obj for obj in argocd_objects(argocd_render()) if obj["metadata"]["name"].endswith("-handover")]
    assert {obj["kind"] for obj in hooks} == {
        "ServiceAccount", "Role", "RoleBinding", "ClusterRole", "ClusterRoleBinding", "Job"}, hooks
    for obj in hooks:
        annotations = obj["metadata"]["annotations"]
        assert annotations["argocd.argoproj.io/hook"] == "PreSync", obj["metadata"]
        assert "HookSucceeded" in annotations["argocd.argoproj.io/hook-delete-policy"], obj["metadata"]
        for rule in obj.get("rules") or []:
            assert rule["resourceNames"] and set(rule["verbs"]) == {"get", "list", "patch"}, rule
    job = next(obj for obj in hooks if obj["kind"] == "Job")
    containers = job["spec"]["template"]["spec"]["containers"]
    assert len(containers) == len(listed), "one container per listed object"
    for container, (kind, _, addon) in zip(containers, listed):
        args = container["args"]
        assert args[0] == "annotate" and kind.lower() in args[3], args
        assert [arg for arg in args if arg.startswith("--field-selector=metadata.name=")], args
        # What the add-on already owns keeps the mark of the add-on's Application.
        assert f"--selector=app.kubernetes.io/instance notin ({addon})" in args, args
        assert args[-2:] == ["argocd.argoproj.io/sync-options=Prune=false", "argocd.argoproj.io/tracking-id-"], args


def main():
    check_refusal()
    check_list()
    check_hook()
    check_argocd_hook()
    print("handover checks passed")


if __name__ == "__main__":
    main()
