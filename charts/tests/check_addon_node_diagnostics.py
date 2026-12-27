"""CI-only render checks for the node diagnostics add-on chart (spec 058).

The workers' namespace, limits, permissions and separation from every other
namespace are checked by check_workload_security.py.
"""
from check_addon_lib import VERSION, base, built, main_values, one, render as render_chart
from check_gateway import render as render_main

NAME = "gameplane-node-diagnostics"


def render(chart, values=None, failure=None, release=NAME, **main):
    install = main_values(**{"captureEnabled": True, **main})
    return render_chart(chart, base(**{"main": install, **(values or {})}), failure=failure, release=release)


def main():
    with built(NAME) as chart:
        objects = render(chart, {"namespace": "captures", "storageClass": "fast"}, podSecurityVersion="v1.35")
        # The operator learns where the workers run from this record.
        assert one(objects, "ConfigMap", "gameplane-addon-node-diagnostics")["data"] == {
            "version": VERSION, "schema": "1", "namespace": "captures", "storageClass": "fast"}
        namespace = one(objects, "Namespace", "captures")["metadata"]
        assert namespace["labels"]["pod-security.kubernetes.io/enforce-version"] == "v1.35"
        # The Argo CD hand-over skips what the add-on owns, which it reads from this label.
        assert namespace["labels"]["app.kubernetes.io/instance"] == NAME
        # Uninstalling removes the privileged namespace with everything in it.
        assert "helm.sh/resource-policy" not in namespace.get("annotations", {})
        assert {obj["metadata"].get("namespace") for obj in objects if obj["kind"] in ("Role", "RoleBinding", "ResourceQuota")} == {"captures"}
        role = one(objects, "ClusterRole", "gameplane-diagnostics-namespace")
        assert role["rules"] == [{"apiGroups": [""], "resources": ["namespaces"], "resourceNames": ["captures"], "verbs": ["get"]}]
        # It runs nothing of its own.
        assert not [obj for obj in objects if obj["kind"] in ("Deployment", "Job", "Pod")]
        render(chart, captureEnabled=False, failure="requires capture.enabled")
        render(chart, operatorEnabled=False, failure="needs the Gameplane operator")
        render(chart, {"namespace": "certs"}, protectedNamespaces="gameplane-system,certs", failure="separate explicit")
        render(chart, release="diagnostics", failure=f'must be installed under the release name "{NAME}", not "diagnostics"')
        render(chart, {"enabled": True}, failure="dditional propert")
    left = [obj["metadata"]["name"] for obj in render_main({"capture": {"enabled": True}}) if "diagnostics" in obj["metadata"]["name"] and obj["kind"] != "ConfigMap"]
    assert not left, left
    print("node diagnostics add-on chart checks passed")


if __name__ == "__main__":
    main()
