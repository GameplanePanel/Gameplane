"""CI-only render checks for installing add-ons from the panel (spec 058, User Story 6).

The installer can only hand out rights it holds and only create kinds it may
write, so its ClusterRole is compared with what the seven add-on charts render.
"""
from check_addon_lib import base, built, main_values, render as render_addon
from check_gateway import one, render

NAME = "gameplane-addon-installer"
WRITE = {"get", "list", "watch", "create", "update", "patch", "delete"}
# Every setting that adds an object or a permission to an add-on.
ADDONS = {
    "gameplane-dns": {"managers": {name: {"enabled": True} for name in ("cloudflare", "ovh", "hetzner", "rfc2136", "zone")},
                      "clusterID": "lint", "offlineCertificates": True},
    "gameplane-sftp": {"serviceType": "LoadBalancer"},
    "gameplane-mcp-server": {"pdb": {"enabled": True}, "replicas": 2},
    "gameplane-audit-syslog-bridge": {"syslog": {"addr": "syslog.example:514"}, "authSecretRef": {"name": "token"},
                                      "pdb": {"enabled": True}, "replicas": 2},
    "gameplane-telemetry-receiver": {},
    "gameplane-monitoring": {"serviceMonitors": {"scrapeNamespaceSelector": {"matchLabels": {"name": "monitoring"}}}},
    "gameplane-node-diagnostics": {},
}
RESOURCES = {"NetworkPolicy": "networkpolicies", "CiliumNetworkPolicy": "ciliumnetworkpolicies"}


def resource(kind):
    return RESOURCES.get(kind, kind.lower() + "s")


def holds(rules, group, name, verbs):
    held = set()
    for rule in rules:
        if group in rule["apiGroups"] and name in rule["resources"] and not rule.get("resourceNames"):
            held |= set(rule["verbs"])
    return set(verbs) <= held


def check_rights(rules):
    for rule in rules:
        for part in ("apiGroups", "resources", "verbs"):
            assert "*" not in rule[part], rule
        assert not {"escalate", "bind", "impersonate"} & set(rule["verbs"]), rule
    needed = set()
    for name, values in ADDONS.items():
        with built(name) as chart:
            objects = render_addon(chart, base(main=main_values(captureEnabled=True, ciliumPolicies="always",
                                                                    controlPlaneNamespace="gameplane-system-credentials"), **values), release=name)
        for obj in objects:
            group = obj["apiVersion"].rpartition("/")[0]
            needed.add((group, resource(obj["kind"])))
            assert holds(rules, group, resource(obj["kind"]), WRITE), f"{name} creates a {obj['kind']} the installer may not write"
            for granted in obj.get("rules") or []:
                for granted_group in granted["apiGroups"]:
                    for item in granted["resources"]:
                        needed.add((granted_group, item))
                        assert holds(rules, granted_group, item, granted["verbs"]), f"{name} grants {granted}, which the installer does not hold"
    # Beyond the charts it holds only what Helm reads while it waits and renders.
    held = {(group, item) for rule in rules for group in rule["apiGroups"] for item in rule["resources"]}
    assert held - needed <= {("apps", "replicasets"), ("discovery.k8s.io", "endpointslices")}, held - needed


def main():
    off = render()
    assert not [obj for obj in off if "addon-installer" in obj["metadata"]["name"] or "addon-requests" in obj["metadata"]["name"]]
    api = one(off, "Deployment", "gameplane-api")["spec"]["template"]["spec"]["containers"][0]
    assert not [env for env in api["env"] if env["name"] == "GAMEPLANE_ADDON_INSTALLER"]

    on = render({"addonInstaller": {"enabled": True, "nodeSelector": {"pool": "management"}}})
    api = one(on, "Deployment", "gameplane-api")["spec"]["template"]["spec"]
    assert {"name": "GAMEPLANE_ADDON_INSTALLER", "value": "true"} in api["containers"][0]["env"]
    # The API gets the two ConfigMaps by name and nothing else (FR-035).
    role = one(on, "Role", "gameplane-api-addon-requests")
    assert role["rules"] == [
        {"apiGroups": [""], "resources": ["configmaps"], "resourceNames": ["gameplane-addon-requests"], "verbs": ["get", "update"]},
        {"apiGroups": [""], "resources": ["configmaps"], "resourceNames": ["gameplane-addon-installer"], "verbs": ["get"]},
    ], role["rules"]
    account = {"kind": "ServiceAccount", "name": NAME, "namespace": "gameplane-system"}
    cluster_role = "gameplane-addon-installer"
    for obj in on:
        if obj["kind"] in ("RoleBinding", "ClusterRoleBinding") and account in obj["subjects"]:
            assert (obj["kind"], obj["roleRef"]["name"]) == ("ClusterRoleBinding", cluster_role), obj
    assert one(on, "ClusterRoleBinding", cluster_role)["subjects"] == [account]

    # A ConfigMap without data keeps what the API and the installer wrote across upgrades.
    for name in ("gameplane-addon-requests", "gameplane-addon-installer"):
        assert "data" not in one(on, "ConfigMap", name)

    deployment = one(on, "Deployment", NAME)["spec"]
    assert (deployment["replicas"], deployment["strategy"]["type"]) == (1, "Recreate")
    pod = deployment["template"]["spec"]
    assert pod["nodeSelector"] == {"pool": "management"} and pod["serviceAccountName"] == NAME
    container = pod["containers"][0]
    assert container["image"].endswith("/addon-installer:dev") and "ports" not in container, container
    policy = one(on, "NetworkPolicy", NAME)["spec"]
    assert policy["policyTypes"] == ["Ingress", "Egress"] and "ingress" not in policy
    assert all({port["port"] for port in rule["ports"]} == {443, 6443} for rule in policy["egress"])

    check_rights(one(on, "ClusterRole", cluster_role)["rules"])

    standalone = {"addonInstaller": {"enabled": True}, "operator": {"enabled": False}}
    render({**standalone, "api": {"standalone": True}}, failure="addonInstaller.enabled does not work with api.standalone")
    render({"addonInstaller": {"enabled": True}, "api": {"enabled": False}}, failure="addonInstaller.enabled needs the panel API")
    print("add-on installer chart checks passed")


if __name__ == "__main__":
    main()
