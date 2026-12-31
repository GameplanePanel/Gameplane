"""CI-only render checks for the SFTP add-on chart (spec 058, spec 040).

What the endpoint renders in each mode is checked by
charts/gameplane-sftp/tests/sftp.sh. These checks cover what is new with a
chart of its own: the presence record, the refusals, the image rules and the
objects that outlive the add-on.
"""
from check_addon_lib import VERSION, base, built, main_values, one, render as render_chart
from check_gateway import render as render_main

NAME = "gameplane-sftp"
REMOTE = {"apiURL": "https://panel.example.com", "serviceTokenSecret": "panel-sftp-token"}


def render(chart, values=None, failure=None, release=NAME, namespace="gameplane-system", **main):
    return render_chart(chart, base(**{"main": main_values(**main), **(values or {})}),
                        failure=failure, release=release, namespace=namespace)


def names(objects):
    return sorted((obj["kind"], obj["metadata"]["name"]) for obj in objects)


def record(objects):
    return one(objects, "ConfigMap", "gameplane-addon-sftp")["data"]


def endpoint(objects):
    return one(objects, "Deployment", NAME)["spec"]["template"]["spec"]["containers"][0]


def check_local(chart):
    objects = render(chart)
    assert names(objects) == [
        ("ConfigMap", "gameplane-addon-sftp"), ("ConfigMap", "gameplane-pki-parts-sftp"),
        ("Deployment", NAME), ("NetworkPolicy", NAME),
        ("Role", "gameplane-api-sftp-host-key"), ("Role", "gameplane-api-sftp-service-token"),
        ("RoleBinding", "gameplane-api-sftp-host-key"), ("RoleBinding", "gameplane-api-sftp-service-token"),
        ("Secret", "gameplane-sftp-host-key"), ("Secret", "gameplane-sftp-service-token"), ("Service", NAME),
    ], names(objects)
    assert all(obj["metadata"]["namespace"] == "gameplane-system" for obj in objects)
    assert record(objects) == {
        "version": VERSION, "schema": "1", "publicAddress": "", "port": "2222", "local": "true",
        "hostKeySecret": "gameplane-sftp-host-key", "serviceTokenSecret": "gameplane-sftp-service-token",
    }, record(objects)
    # Clients pin the host key, and a revoked token can never be registered again: both outlive helm uninstall.
    for secret in ("gameplane-sftp-host-key", "gameplane-sftp-service-token"):
        assert one(objects, "Secret", secret)["metadata"]["annotations"]["helm.sh/resource-policy"] == "keep"
    env = {item["name"]: item.get("value") for item in endpoint(objects)["env"]}
    assert env["GAMEPLANE_SFTP_DEFAULT_NAMESPACE"] == "gameplane-games", env
    assert not [obj for obj in render(chart, networkPolicies=False) if obj["kind"] == "NetworkPolicy"]


def check_node_port(chart):
    """The record leads to the port users reach, not to the one inside the cluster."""
    assert record(render(chart, {"serviceType": "LoadBalancer"}))["port"] == "2222"
    fixed = render(chart, {"serviceType": "NodePort", "nodePort": 30222})
    assert record(fixed)["port"] == "30222" and "nodePortService" not in record(fixed), record(fixed)
    assert len(one(fixed, "Role", "gameplane-api-sftp-host-key")["rules"]) == 1
    picked = render(chart, {"serviceType": "NodePort"})
    assert record(picked)["nodePortService"] == NAME, record(picked)
    assert one(picked, "Role", "gameplane-api-sftp-host-key")["rules"][1] == {
        "apiGroups": [""], "resources": ["services"], "resourceNames": [NAME], "verbs": ["get"],
    }


def check_remote(chart):
    for api in (True, False):
        objects = render(chart, REMOTE, apiEnabled=api)
        # This cluster's API does not serve the endpoint, so it may read none of its Secrets.
        assert names(objects) == [
            ("ConfigMap", "gameplane-addon-sftp"), ("ConfigMap", "gameplane-pki-parts-sftp"),
            ("Deployment", NAME), ("NetworkPolicy", NAME),
            ("Secret", "gameplane-sftp-host-key"), ("Service", NAME),
        ], names(objects)
        assert record(objects)["local"] == "false" and record(objects)["serviceTokenSecret"] == ""


def check_refusals(chart):
    render(chart, apiEnabled=False, failure="requires apiURL")
    render(chart, standalone=True, operatorEnabled=False, failure="cannot run with a standalone panel")
    render(chart, {"apiURL": "https://panel.example.com"}, failure="serviceTokenSecret must name a Secret")
    render(chart, {**REMOTE, "apiURL": "http://panel.example.com"}, failure="must be an https:// URL")
    render(chart, release="sftp", failure=f'must be installed under the release name "{NAME}", not "sftp"')
    render(chart, version="999.0.0", failure="an add-on must have the same minor version as the main chart")
    # The old spelling is a typo here, not a setting without effect.
    for old in ({"sftp": {"port": 2222}}, {"enabled": True}):
        # Helm 3 and Helm 4 word the refusal differently.
        render(chart, old, failure="dditional propert")


def check_images(chart):
    registry = "registry.example/gameplane"
    edge = endpoint(render(chart))
    assert (edge["image"], edge["imagePullPolicy"]) == (f"{registry}/sftp:edge", "Always"), edge
    tagged = endpoint(render(chart, {"image": {"registry": registry, "tag": "dev"}}))
    assert (tagged["image"], tagged["imagePullPolicy"]) == (f"{registry}/sftp:dev", "IfNotPresent"), tagged
    # A full reference keeps the configured policy, even on a checkout.
    custom = "registry.example/pinned:123"
    pinned = endpoint(render(chart, {"imageRef": custom, "image": {"registry": registry, "pullPolicy": "Never"}}))
    assert (pinned["image"], pinned["imagePullPolicy"]) == (custom, "Never"), pinned


def check_main_chart():
    """The main chart renders nothing of SFTP and only follows the add-on's record."""
    objects = render_main()
    left = [name for name in names(objects) if "sftp" in name[1]]
    assert not left, left


def main():
    with built(NAME) as chart:
        check_local(chart)
        check_node_port(chart)
        check_remote(chart)
        check_refusals(chart)
        check_images(chart)
    check_main_chart()
    print("SFTP add-on chart checks passed")


if __name__ == "__main__":
    main()
