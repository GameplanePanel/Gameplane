"""CI-only render checks for the audit syslog bridge add-on chart (spec 058)."""
from check_addon_lib import VERSION, base, built, main_values, one, render as render_chart
from check_gateway import render as render_main

NAME = "gameplane-audit-syslog-bridge"
TOKEN = "gameplane-audit-syslog-bridge-token"
OFFLINE = {"syslog": {"addr": "logs.example:514"}, "authSecretRef": {"name": "audit-token", "key": "header"}}


def render(chart, values=None, failure=None, release=NAME, **main):
    return render_chart(chart, base(**{"main": main_values(**main), **OFFLINE, **(values or {})}), failure=failure, release=release)


def bridge(objects):
    return one(objects, "Deployment", NAME)["spec"]["template"]["spec"]["containers"][0]


def check_objects(chart):
    objects = render(chart)
    assert sorted((obj["kind"], obj["metadata"]["name"]) for obj in objects) == [
        ("ConfigMap", "gameplane-addon-audit-syslog-bridge"), ("ConfigMap", "gameplane-pki-parts-audit-syslog-bridge"),
        ("Deployment", NAME), ("NetworkPolicy", NAME), ("Service", NAME),
    ]
    # The API sends events only to this address, and only while the record is there.
    assert one(objects, "ConfigMap", "gameplane-addon-audit-syslog-bridge")["data"] == {
        "version": VERSION, "schema": "1", "webhookURL": f"https://{NAME}.gameplane-system.svc:8515/"}
    env = {item["name"]: item for item in bridge(objects)["env"]}
    assert env["SYSLOG_ADDR"]["value"] == "logs.example:514"
    assert env["AUTH_HEADER"]["valueFrom"]["secretKeyRef"] == {"name": "audit-token", "key": "header"}
    policy = one(objects, "NetworkPolicy", NAME)["spec"]
    assert policy["ingress"][0] == {"from": [{"podSelector": {"matchLabels": {"app.kubernetes.io/name": "gameplane-api"}}}],
                                    "ports": [{"protocol": "TCP", "port": 8515}]}
    # Besides the API only the node gets in, and only to the health check.
    assert [rule["ports"] for rule in policy["ingress"][1:]] == [[{"protocol": "TCP", "port": 8081}]], policy["ingress"]
    assert not [obj for obj in render(chart, networkPolicies=False) if obj["kind"] == "NetworkPolicy"]
    # A standalone panel forwards its audit events too.
    render(chart, standalone=True, operatorEnabled=False)


def check_token(chart):
    # Offline, a generated token would change with every render.
    render(chart, {"authSecretRef": {"name": ""}}, failure="authSecretRef.name is required for a render without a cluster")
    text = (chart / "templates" / "audit-syslog-bridge.yaml").read_text(encoding="utf-8")
    assert f'$token := "{TOKEN}"' in text and "helm.sh/resource-policy: keep" in text
    assert 'lookup "v1" "Secret" .Release.Namespace $token' in text, "an upgrade must keep the live token"


def check_refusals(chart):
    render(chart, {"syslog": {"addr": ""}}, failure="syslog.addr is required")
    render(chart, apiEnabled=False, failure="needs the Gameplane API")
    render(chart, release="bridge", failure=f'must be installed under the release name "{NAME}", not "bridge"')
    render(chart, {"enabled": True}, failure="dditional propert")


def check_images(chart):
    registry = "registry.example/gameplane"
    assert (bridge(render(chart))["image"], bridge(render(chart))["imagePullPolicy"]) == (f"{registry}/audit-syslog-bridge:edge", "Always")
    tagged = bridge(render(chart, {"image": {"registry": registry, "tag": "dev"}}))
    assert (tagged["image"], tagged["imagePullPolicy"]) == (f"{registry}/audit-syslog-bridge:dev", "IfNotPresent"), tagged


def check_main_chart():
    """Without a URL the API gets no webhook flag; one of its own is passed on as before."""
    def api(values):
        return one(render_main(values), "Deployment", "gameplane-api")["spec"]["template"]["spec"]["containers"][0]

    assert not [obj for obj in render_main() if NAME in obj["metadata"]["name"]]
    plain = api({})
    assert not [arg for arg in plain["args"] if arg.startswith("--audit-webhook-url")]
    assert "GAMEPLANE_AUDIT_WEBHOOK_AUTH" not in {item["name"] for item in plain["env"]}
    own = api({"api": {"audit": {"webhook": {"url": "https://siem.example/", "authSecretRef": {"name": "siem", "key": "header"}}}}})
    assert "--audit-webhook-url=https://siem.example/" in own["args"]
    auth = next(item for item in own["env"] if item["name"] == "GAMEPLANE_AUDIT_WEBHOOK_AUTH")
    assert auth["valueFrom"]["secretKeyRef"] == {"name": "siem", "key": "header"}


def main():
    with built(NAME) as chart:
        check_objects(chart)
        check_token(chart)
        check_refusals(chart)
        check_images(chart)
    check_main_chart()
    print("audit syslog bridge add-on chart checks passed")


if __name__ == "__main__":
    main()
