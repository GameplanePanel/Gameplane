"""CI-only checks for the certificates of Gameplane's own parts (spec 057).

The charts render no key. They list the parts, and grant the issuer rights on
exactly the Secrets it may own. The issuer is the Deployment gameplane-pki: the
operator gets no right to write Secrets in the release namespace.
"""
import json
from pathlib import Path
import re

import yaml

from check_addon_lib import base, built, main_values
from check_addon_lib import render as render_addon
from check_gateway import one, render, settings

ROOT = Path(__file__).resolve().parents[2]
SYSTEM = "gameplane-system"


def names(service, namespace=SYSTEM):
    return [service, f"{service}.{namespace}", f"{service}.{namespace}.svc", f"{service}.{namespace}.svc.cluster.local"]


def parts(objects, name="gameplane-pki-parts"):
    """Return {role or role/instance: (serves, calls, DNS names)} of one part list."""
    config = one(objects, "ConfigMap", name)
    assert config["metadata"]["labels"]["gameplane.local/pki-parts"] == "true"
    out = {}
    for part in json.loads(config["data"]["parts.json"]):
        assert set(part) <= {"role", "instance", "dnsNames", "serves", "calls"}, part
        key = part["role"] + ("/" + part["instance"] if "instance" in part else "")
        out[key] = (part.get("serves", False), part.get("calls", False), part.get("dnsNames", []))
    return out


def secret_rules(objects):
    role = one(objects, "Role", "gameplane-pki")
    assert role["metadata"]["namespace"] == SYSTEM
    return [rule for rule in role["rules"] if rule["resources"] == ["secrets"]]


def check_main():
    objects = render()
    both = (True, True)
    assert parts(objects) == {
        "api": (*both, names("gameplane-api")), "web": (*both, [*names("gameplane-web"), "localhost"]), "operator": (*both, names("gameplane-operator")),
    }
    # Without the web front end people port-forward to the API instead.
    assert parts(render({"web": {"enabled": False}})) == {
        "api": (*both, [*names("gameplane-api"), "localhost"]), "operator": (*both, names("gameplane-operator"))}
    one(objects, "Deployment", "gameplane-pki")
    assert one(objects, "RoleBinding", "gameplane-pki")["subjects"] == [
        {"kind": "ServiceAccount", "name": "gameplane-pki", "namespace": SYSTEM}]

    # The names in the Role are the names the issuer derives, no more and no less.
    create, named = secret_rules(objects)
    assert create["verbs"] == ["create"] and "resourceNames" not in create
    assert named["verbs"] == ["get", "update", "delete"]
    source = (ROOT / "pki" / "identity.go").read_text(encoding="utf-8")
    control_plane = set(re.findall(r'Role\w+\s+Role = "([a-z-]+)"', source.split("RoleAgent ")[0]))
    providers = re.search(r"RoleDNSManager: \{([^}]*)\}", (ROOT / "pki" / "issuer" / "parts.go").read_text(encoding="utf-8"))
    expected = {f"gameplane-pki-{role}" for role in control_plane - {"dns-manager"}}
    expected |= {f"gameplane-pki-dns-manager-{name}" for name in re.findall(r'"([a-z0-9]+)"', providers.group(1))}
    assert set(named["resourceNames"]) == expected | {"gameplane-ca"}, named["resourceNames"]

    args = one(objects, "Deployment", "gameplane-operator")["spec"]["template"]["spec"]["containers"][0]["args"]
    assert [arg for arg in args if arg.startswith("--pki-")] == [
        f"--pki-namespace={SYSTEM}", "--pki-certificate-lifetime=2160h", "--pki-renew-before=720h"]
    assert one(objects, "Role", "gameplane-operator-pki")["rules"] == [
        {"apiGroups": [""], "resources": ["secrets"], "resourceNames": ["gameplane-ca", "gameplane-pki-operator"], "verbs": ["get"]}]
    args = one(objects, "Deployment", "gameplane-pki")["spec"]["template"]["spec"]["containers"][0]["args"]
    assert args == ["pki", "serve", f"--namespace={SYSTEM}", "--certificate-lifetime=2160h", "--renew-before=720h"], args
    placed = render({"pki": {"nodeSelector": {"role": "management"}, "priorityClassName": "high"}})
    pod = one(placed, "Deployment", "gameplane-pki")["spec"]["template"]["spec"]
    assert pod["nodeSelector"] == {"role": "management"} and pod["priorityClassName"] == "high"


def volumes(objects, deployment):
    return {vol["name"]: vol["secret"] for vol in one(objects, "Deployment", deployment)["spec"]["template"]["spec"]["volumes"]
            if "secret" in vol}


def check_callers():
    """The API and the gateway mount their own certificate; the old ones are optional everywhere."""
    objects = render({"gateway": settings()})
    for name, own, folder in (("api", "gameplane-pki-api", "/etc/gameplane/pki"), ("gateway", "gameplane-pki-gateway", "/tls/pki"),
                              ("operator", None, None)):
        mounted = volumes(objects, f"gameplane-{name}")
        for old in ("agent-ca", "agent-client"):
            assert mounted[old]["secretName"] == f"gameplane-{old}" and mounted[old]["optional"] is True, (name, mounted)
        assert mounted["agent-ca"]["items"] == [{"key": "ca.crt", "path": "ca.crt"}], (name, mounted)
        container = one(objects, "Deployment", f"gameplane-{name}")["spec"]["template"]["spec"]["containers"][0]
        if own is None:
            # The operator issues its own certificate, so a mount would hold its first start back.
            assert "pki" not in mounted
            continue
        assert mounted["pki"]["secretName"] == own and not mounted["pki"].get("optional"), (name, mounted)
        assert f"--pki-dir={folder}" in container["args"], container["args"]
        assert {"name": "pki", "mountPath": folder, "readOnly": True} in container["volumeMounts"]


def check_no_keys():
    """No render makes a certificate or a key, whatever is switched on."""
    for values in ({}, {"gateway": settings()}, {"api": {"enabled": False}}, {"operator": {"enabled": False}, "api": {"standalone": True}}):
        for obj in render(values):
            held = {**obj.get("data", {}), **obj.get("stringData", {})} if obj["kind"] == "Secret" else {}
            assert not {"ca.key", "tls.key"} & held.keys(), obj["metadata"]["name"]


def check_dns():
    """The hub and the managers mount what the issuer writes, also in a render without a cluster."""
    with built("gameplane-dns") as chart:
        objects = render_addon(chart, base(main=main_values(controlPlaneNamespace="gameplane-system-credentials"),
                                           clusterID="cluster-a", managers={"cloudflare": {"enabled": True}, "zone": {"enabled": True}}),
                               release="gameplane-dns")
    for name, secret in (("hub", "dns-hub"), ("cloudflare", "dns-manager-cloudflare"), ("zone", "dns-manager-zone")):
        assert volumes(objects, f"gameplane-dns-{name}")["tls"]["secretName"] == f"gameplane-pki-{secret}"


def check_without_operator():
    objects = render({"api": {"enabled": False}, "operator": {"enabled": False}, "web": {"enabled": False}, "gateway": settings()})
    assert parts(objects) == {"gateway": (False, True, [])}
    deployment = one(objects, "Deployment", "gameplane-pki")["spec"]
    pod = deployment["template"]["spec"]
    container = pod["containers"][0]
    assert deployment["replicas"] == 1 and deployment["strategy"] == {"type": "Recreate"}
    assert container["args"][:2] == ["pki", "serve"] and container["image"].endswith("/api:dev")
    assert pod["securityContext"]["runAsNonRoot"] is True
    assert container["securityContext"]["readOnlyRootFilesystem"] is True
    assert pod["serviceAccountName"] == "gameplane-pki"
    assert one(objects, "RoleBinding", "gameplane-pki")["subjects"][0]["name"] == "gameplane-pki"
    policy = one(objects, "NetworkPolicy", "gameplane-pki")["spec"]
    labels = deployment["template"]["metadata"]["labels"]
    assert policy["podSelector"]["matchLabels"].items() <= labels.items()
    assert sorted(policy["policyTypes"]) == ["Egress", "Ingress"]


def check_own_ca():
    for values in ({"pki": {"caSecretRef": {"name": "own"}}}, {"api": {"agentMTLS": {"caSecretRef": {"name": "own"}}}}):
        objects = render({**values, "operator": {"agentCASecretNamespace": "certificates"}})
        role = one(objects, "Role", "gameplane-pki-ca")
        assert role["metadata"]["namespace"] == "certificates"
        assert role["rules"] == [{"apiGroups": [""], "resources": ["secrets"], "resourceNames": ["own"], "verbs": ["get"]}]
        args = one(objects, "Deployment", "gameplane-pki")["spec"]["template"]["spec"]["containers"][0]["args"]
        assert "--ca-secret=own" in args and "--ca-secret-namespace=certificates" in args
        args = one(objects, "Deployment", "gameplane-operator")["spec"]["template"]["spec"]["containers"][0]["args"]
        assert "--pki-ca-secret-name=own" in args and "--pki-ca-secret-namespace=certificates" in args
        assert one(objects, "Role", "gameplane-operator-pki")["rules"][0]["resourceNames"] == ["gameplane-pki-operator"]
        assert [subject["name"] for subject in one(objects, "RoleBinding", "gameplane-pki-ca")["subjects"]] == [
            "gameplane-pki", "gameplane-operator"]
    render({"pki": {"caSecretRef": {"name": "a"}}, "api": {"agentMTLS": {"caSecretRef": {"name": "b"}}}}, failure="name different CAs")


def check_lifetimes():
    render({"pki": {"certificateLifetime": "2h", "renewBefore": "60m"}})
    for values, failure in (
        ({"certificateLifetime": "2h", "renewBefore": "61m"}, "at most half"),
        ({"certificateLifetime": "30m", "renewBefore": "1m"}, "at least 1h"),
        ({"certificateLifetime": "1h", "renewBefore": "599s"}, "at least 10m"),
        ({"certificateLifetime": "90 days"}, "whole number of hours"),
    ):
        render({"pki": values}, failure=failure)


def check_addons():
    expected = {
        "sftp": {"sftp": (True, True, names("gameplane-sftp-metrics"))},
        "audit-syslog-bridge": {"audit-bridge": (True, False, names("gameplane-audit-syslog-bridge"))},
        "telemetry-receiver": {"telemetry-receiver": (True, False, names("gameplane-telemetry-receiver"))},
        "monitoring": {"monitoring": (False, True, [])},
        "dns": {
            "dns-hub": (True, True, names("gameplane-dns-hub")),
            "dns-manager/cloudflare": (True, False, names("gameplane-dns-cloudflare")),
            "dns-manager/zone": (True, False, names("gameplane-dns-zone")),
        },
    }
    for addon, want in expected.items():
        with built(f"gameplane-{addon}") as chart:
            values = yaml.safe_load((chart / "ci" / "lint-values.yaml").read_text(encoding="utf-8"))
            objects = render_addon(chart, values, release=f"gameplane-{addon}")
            assert parts(objects, f"gameplane-pki-parts-{addon}") == want, addon
            if addon in ("sftp", "telemetry-receiver", "dns"):
                # An add-on with a scrape target needs the certificate
                # Prometheus presents, also without the monitoring add-on.
                scraped = render_addon(chart, {**values, "serviceMonitor": {"enabled": True}}, release=f"gameplane-{addon}")
                assert parts(scraped, f"gameplane-pki-parts-{addon}") == {**want, "monitoring": (False, True, [])}, addon


def main():
    check_main()
    check_callers()
    check_no_keys()
    check_dns()
    check_without_operator()
    check_own_ca()
    check_lifetimes()
    check_addons()
    print("Certificate part list render assertions passed")


if __name__ == "__main__":
    main()
