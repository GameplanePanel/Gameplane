"""CI-only render checks: every link between Gameplane's parts is encrypted (spec 057).

The port list is specs/057-encrypt-internal-connections/contracts/ports.md. A
new container port of a covered part must be added there and here, with its
protection; the health ports are the only plain ones.
"""
import json

import yaml

from check_addon_lib import base, built, main_values, render as render_addon
from check_gateway import one, render

# Part -> {port name: number}.
PORTS = {
    "gameplane-api": {"mtls": 8443, "health": 8081, "ingress": 8444, "metrics": 9090},
    "gameplane-web": {"https": 8443, "health": 8081},
    "gameplane-audit-syslog-bridge": {"mtls": 8515, "health": 8081},
    "gameplane-telemetry-receiver": {"mtls": 8443, "health": 8081, "dashboard": 8444, "metrics": 9090},
}
# Service entries of the release before, for its Pods while an upgrade replaces
# them. No new Pod has a port of that name.
OLD_ENTRIES = {
    "gameplane-api": 80, "gameplane-web": 80,
    "gameplane-audit-syslog-bridge": 8514, "gameplane-telemetry-receiver": 8080,
}
NAMESPACE = "gameplane-system"
NGINX = "nginx.ingress.kubernetes.io/backend-protocol"


def check_part(objects, name):
    pod = one(objects, "Deployment", name)["spec"]["template"]["spec"]
    container = pod["containers"][0]
    ports = {port["name"]: port["containerPort"] for port in container["ports"]}
    assert ports.items() <= PORTS[name].items(), (name, ports)
    for probe in ("livenessProbe", "readinessProbe", "startupProbe"):
        if probe in container:
            assert container[probe]["httpGet"]["port"] == "health", (name, probe)
            assert container[probe]["httpGet"].get("scheme", "HTTP") == "HTTP", (name, probe)
    entries = {port["name"]: port for port in one(objects, "Service", name)["spec"]["ports"]}
    assert "health" not in entries and all(port["targetPort"] != "health" for port in entries.values()), (name, entries)
    old = entries.pop("http")
    assert (old["port"], old["targetPort"]) == (OLD_ENTRIES[name], "http") and "http" not in ports, (name, old)
    assert {port["targetPort"] for port in entries.values()} <= ports.keys(), (name, entries)
    return entries


def plain_addresses(objects):
    """Every http:// address that names a Service of this install."""
    found = []

    def walk(value, where):
        if isinstance(value, dict):
            for key, item in value.items():
                walk(item, f"{where}.{key}")
        elif isinstance(value, list):
            for item in value:
                walk(item, where)
        elif isinstance(value, str) and "http://gameplane-" in value:
            found.append((where, value))

    for obj in objects:
        walk(obj, f"{obj['kind']}/{obj['metadata']['name']}")
    return found


def check_ingress(values, service):
    objects = render({"ingress": {"enabled": True, "host": "panel.example.org"}, **values})
    ingresses = [obj for obj in objects if obj["kind"] == "Ingress"]
    assert ingresses
    for ingress in ingresses:
        assert ingress["metadata"]["annotations"][NGINX] == "HTTPS", ingress["metadata"]
        for rule in ingress["spec"]["rules"]:
            for path in rule["http"]["paths"]:
                backend = path["backend"]["service"]
                assert (backend["name"], backend["port"]) == (service, {"name": "https"}), backend
    own = render({"ingress": {"enabled": True, "host": "panel.example.org", "annotations": {NGINX: "GRPCS"}}, **values})
    assert {obj["metadata"]["annotations"][NGINX] for obj in own if obj["kind"] == "Ingress"} == {"GRPCS"}
    return objects


def check_monitors(objects, want):
    """Every scrape target is read over TLS with the monitoring certificate."""
    found = {}
    for obj in objects:
        if obj["kind"] not in ("ServiceMonitor", "PodMonitor"):
            continue
        # The certificate's Secret is looked up in the namespace of the monitor.
        assert obj["metadata"]["namespace"] == NAMESPACE, obj["metadata"]
        for endpoint in obj["spec"].get("endpoints") or obj["spec"]["podMetricsEndpoints"]:
            assert endpoint["scheme"] == "https" and "bearerTokenSecret" not in endpoint, endpoint
            config = dict(endpoint["tlsConfig"])
            found[obj["metadata"]["name"]] = (endpoint["port"], config.pop("serverName"))
            secret = "gameplane-pki-monitoring"
            assert config == {
                "ca": {"secret": {"name": secret, "key": "ca.crt"}}, "cert": {"secret": {"name": secret, "key": "tls.crt"}},
                "keySecret": {"name": secret, "key": "tls.key"},
            }, config
    assert found == want, found


def check_metrics():
    monitoring = {"serviceMonitors": {"externallyManagedPolicy": True}}
    monitored = {"serviceMonitor": {"enabled": True}}
    cases = {
        "gameplane-monitoring": (monitoring, {
            "gameplane-operator": ("metrics", f"gameplane-operator.{NAMESPACE}.svc"),
            "gameplane-api": ("metrics", f"gameplane-api.{NAMESPACE}.svc"),
            "gameplane-agent": ("metrics-tls", "agent.metrics.gameplane.internal"),
            "gameplane-tunnel": ("metrics-tls", "tunnel.metrics.gameplane.internal"),
        }),
        "gameplane-sftp": (monitored, {"gameplane-sftp": ("metrics", f"gameplane-sftp-metrics.{NAMESPACE}.svc")}),
        "gameplane-dns": (monitored, {"gameplane-dns-hub": ("metrics", "gameplane-dns-hub")}),
        "gameplane-telemetry-receiver": (monitored, {
            "gameplane-telemetry-receiver": ("metrics", f"gameplane-telemetry-receiver.{NAMESPACE}.svc"),
        }),
    }
    for name, (values, want) in cases.items():
        with built(name) as chart:
            lint = yaml.safe_load((chart / "ci" / "lint-values.yaml").read_text(encoding="utf-8"))
            check_monitors(render_addon(chart, {**lint, **values}, release=name), want)


def check_main():
    objects = check_ingress({}, "gameplane-web")
    assert "https" not in check_part(objects, "gameplane-api"), "browsers reach the API through the web front end only"
    assert check_part(objects, "gameplane-web")["https"]["port"] == 443
    assert not plain_addresses(objects), plain_addresses(objects)

    alone = check_ingress({"web": {"enabled": False}}, "gameplane-api")
    assert check_part(alone, "gameplane-api")["https"]["targetPort"] == "ingress"

    # A controller without that annotation reads its settings from the Service.
    traefik = {"traefik.ingress.kubernetes.io/service.serversscheme": "https"}
    for values, service in (({}, "gameplane-web"), ({"web": {"enabled": False}}, "gameplane-api")):
        annotated = render({"ingress": {"serviceAnnotations": traefik}, **values})
        assert traefik.items() <= one(annotated, "Service", service)["metadata"]["annotations"].items()


def check_addons():
    cases = {
        "gameplane-audit-syslog-bridge": {"syslog": {"addr": "logs.example:514"}, "authSecretRef": {"name": "token"}},
        "gameplane-telemetry-receiver": {"dashboard": {"tokenSecretRef": {"name": "dashboard"}}, "publicSummary": {"enabled": True}},
        "gameplane-sftp": {},
    }
    for name, values in cases.items():
        with built(name) as chart:
            objects = render_addon(chart, base(main=main_values(), **values), release=name)
        assert not plain_addresses(objects), plain_addresses(objects)
        if name in PORTS:
            check_part(objects, name)
        parts = one(objects, "ConfigMap", name.replace("gameplane-", "gameplane-pki-parts-"))
        for part in json.loads(parts["data"]["parts.json"]):
            secret = f"gameplane-pki-{part['role']}"
            volumes = one(objects, "Deployment", name)["spec"]["template"]["spec"]["volumes"]
            assert secret in {vol.get("secret", {}).get("secretName") for vol in volumes}, (name, volumes)


def main():
    check_main()
    check_addons()
    check_metrics()
    print("internal TLS chart checks passed")


if __name__ == "__main__":
    main()
