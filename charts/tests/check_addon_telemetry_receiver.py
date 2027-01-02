"""CI-only render checks for the telemetry receiver add-on chart (spec 058).

The chart renders what the main chart rendered while the receiver was one of
its settings: the same object names, labels and ports, so the volume the main
release hands over is adopted and the panel finds the Service where it was.
"""
from check_addon_lib import VERSION, base, built, main_values, one, render as render_chart

NAME = "gameplane-telemetry-receiver"
TOKEN = {"dashboard": {"tokenSecretRef": {"name": "receiver-dashboard"}}}


def render(chart, failure=None, release=NAME, namespace="gameplane-system", **values):
    # A chart from a checkout runs the edge images unless a tag is given.
    values.setdefault("image", {"registry": "registry.example/gameplane", "tag": "dev"})
    return render_chart(chart, base(**values), failure=failure, release=release, namespace=namespace)


def kinds(objects):
    return sorted((obj["kind"], obj["metadata"]["name"]) for obj in objects)


def check_default(chart):
    objects = render(chart)
    assert kinds(objects) == [
        ("ConfigMap", "gameplane-addon-telemetry-receiver"), ("ConfigMap", "gameplane-pki-parts-telemetry-receiver"),
        ("Deployment", NAME), ("NetworkPolicy", NAME),
        ("PersistentVolumeClaim", f"{NAME}-data"), ("Service", NAME),
    ], kinds(objects)
    assert all(obj["metadata"]["namespace"] == "gameplane-system" for obj in objects)

    record = one(objects, "ConfigMap", "gameplane-addon-telemetry-receiver")["data"]
    assert record == {
        "version": VERSION, "schema": "1",
        "ingestURL": "https://gameplane-telemetry-receiver.gameplane-system.svc:8443/ingest",
    }, record

    deployment = one(objects, "Deployment", NAME)["spec"]
    assert deployment["replicas"] == 1 and deployment["strategy"] == {"type": "Recreate"}
    assert deployment["selector"] == {"matchLabels": {"app.kubernetes.io/name": NAME}}
    pod = deployment["template"]["spec"]
    assert pod["securityContext"] == {
        "runAsNonRoot": True, "runAsUser": 65532, "fsGroup": 65532, "seccompProfile": {"type": "RuntimeDefault"},
    }
    receiver = pod["containers"][0]
    assert receiver["image"] == "registry.example/gameplane/telemetry-receiver:dev", receiver["image"]
    assert receiver["imagePullPolicy"] == "IfNotPresent"
    edge = one(render(chart, image={"registry": "registry.example/gameplane"}), "Deployment", NAME)
    edge = edge["spec"]["template"]["spec"]["containers"][0]
    assert (edge["image"], edge["imagePullPolicy"]) == ("registry.example/gameplane/telemetry-receiver:edge", "Always"), edge
    # A configured pull policy does not apply to the moving edge tag.
    never = one(render(chart, image={"registry": "registry.example/gameplane", "pullPolicy": "Never"}), "Deployment", NAME)
    assert never["spec"]["template"]["spec"]["containers"][0]["imagePullPolicy"] == "Always", never
    assert receiver["ports"] == [{"name": "mtls", "containerPort": 8443}, {"name": "health", "containerPort": 8081}, {"name": "metrics", "containerPort": 9090}]
    env = {item["name"]: item.get("value") for item in receiver["env"]}
    assert env == {
        "PKI_DIR": "/etc/gameplane/pki", "LISTEN_ADDR": ":8443", "DASHBOARD_LISTEN_ADDR": ":8444", "HEALTH_ADDR": ":8081",
        "METRICS_ADDR": ":9090",
        "DATA_DIR": "/data", "PUBLIC_SUMMARY": "false", "RETENTION_DAYS": "730",
        "ACTIVITY_EXPIRY_DAYS": "90", "INGEST_SOURCE_DAILY_LIMIT": "20", "INGEST_POW": "false",
        "INGEST_POW_TARGET_PER_MIN": "60", "INGEST_POW_MIN_BITS": "0", "INGEST_POW_MAX_BITS": "22",
        "INGEST_CLAIM_POW_BITS": "20",
    }, env
    certificate = {"name": "pki", "secret": {"secretName": "gameplane-pki-telemetry-receiver"}}
    assert pod["volumes"] == [certificate, {"name": "data", "persistentVolumeClaim": {"claimName": f"{NAME}-data"}}]

    service = one(objects, "Service", NAME)["spec"]
    assert service["selector"] == {"app.kubernetes.io/name": NAME}
    # The last port reaches only Pods from before spec 057, during an upgrade.
    assert service["ports"] == [
        {"name": "mtls", "port": 8443, "targetPort": "mtls"}, {"name": "metrics", "port": 9090, "targetPort": "metrics"},
        {"name": "http", "port": 8080, "targetPort": "http"},
    ]

    # Only the API may post reports; the node reaches the health check only.
    policy = one(objects, "NetworkPolicy", NAME)["spec"]
    assert policy["ingress"][0] == {
        "from": [{"podSelector": {"matchLabels": {"app.kubernetes.io/name": "gameplane-api"}}}],
        "ports": [{"protocol": "TCP", "port": 8443}],
    }, policy["ingress"]
    assert [rule["ports"] for rule in policy["ingress"][1:]] == [[{"protocol": "TCP", "port": 8081}]], policy["ingress"]


def check_volume(chart):
    claim = one(render(chart), "PersistentVolumeClaim", f"{NAME}-data")
    # Helm reads the mark from the release on uninstall, so it must be rendered.
    assert claim["metadata"]["annotations"] == {"helm.sh/resource-policy": "keep"}, claim["metadata"]
    assert claim["spec"] == {"accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "1Gi"}}}
    sized = one(render(chart, persistence={"enabled": True, "size": "5Gi", "storageClassName": "fast"}),
                "PersistentVolumeClaim", f"{NAME}-data")["spec"]
    assert sized["storageClassName"] == "fast" and sized["resources"]["requests"]["storage"] == "5Gi"

    temporary = render(chart, persistence={"enabled": False}, replicas=2)
    assert ("PersistentVolumeClaim", f"{NAME}-data") not in kinds(temporary)
    pod = one(temporary, "Deployment", NAME)["spec"]
    assert pod["replicas"] == 2 and pod["template"]["spec"]["volumes"][1:] == [{"name": "data", "emptyDir": {}}]


def check_refusals(chart):
    render(chart, release="telemetry", failure=f'must be installed under the release name "{NAME}", not "telemetry"')
    render(chart, main=main_values(apiEnabled=False), failure="needs the Gameplane API")
    render(chart, main=main_values(version="999.0.0"), failure="an add-on must have the same minor version as the main chart")
    # A standalone panel has an API, so the receiver may sit beside it.
    render(chart, main=main_values(standalone=True, operatorEnabled=False))
    render(chart, replicas=2, failure="replicas must be 1 while persistence.enabled is true")
    render(chart, retentionDays=364, failure="retentionDays must be at least 365")
    render(chart, activityExpiryDays=30, failure="activityExpiryDays must be at least 31")
    render(chart, ingestPow={"claimBits": 27}, failure="ingestPow.claimBits must be between 0 and 26")
    render(chart, ingestPow={"targetPerMinute": 0}, failure="ingestPow.targetPerMinute must be at least 1")
    render(chart, ingestPow={"maxBits": 27}, failure="ingestPow.maxBits must be at most 26")
    render(chart, ingestPow={"minBits": 10, "maxBits": 5}, failure="ingestPow.maxBits must be at least minBits")
    render(chart, pdb={"enabled": True, "minAvailable": 1, "maxUnavailable": 1}, failure="pdb must set only one of")


def check_network_rules(chart):
    off = render(chart, main=main_values(networkPolicies=False))
    assert "NetworkPolicy" not in [obj["kind"] for obj in off], kinds(off)

    selector = {"matchLabels": {"kubernetes.io/metadata.name": "monitoring"}}
    peers = [{"namespaceSelector": {"matchLabels": {"team": "ops"}}}]
    monitored = render(chart, dashboard={**TOKEN["dashboard"], "ingressFrom": peers},
                       serviceMonitor={"enabled": True, "scrapeNamespaceSelector": selector})
    ingress = one(monitored, "NetworkPolicy", NAME)["spec"]["ingress"]
    dashboard = {"ports": [{"protocol": "TCP", "port": 8444}]}
    metrics = {"ports": [{"protocol": "TCP", "port": 9090}]}
    assert ingress[2:] == [{"from": peers, **dashboard}, {"from": [{"namespaceSelector": selector}], **metrics}], ingress
    # The alert reads that target, so it comes only with the monitor.
    monitor = {"enabled": True, "scrapeNamespaceSelector": selector}
    alerting = render(chart, **TOKEN, serviceMonitor=monitor, prometheusRule={"enabled": True, "labels": {"release": "prom"}})
    rule = one(alerting, "PrometheusRule", NAME)
    assert rule["metadata"]["labels"]["release"] == "prom"
    assert [r["alert"] for r in rule["spec"]["groups"][0]["rules"]] == ["GameplaneTelemetryReceiverDown"], rule
    for quiet in (render(chart, **TOKEN, serviceMonitor=monitor), render(chart, **TOKEN, prometheusRule={"enabled": True}),
                  render(chart, prometheusRule={"enabled": True})):
        assert "PrometheusRule" not in [obj["kind"] for obj in quiet], kinds(quiet)
    # Without a dashboard token there is no dashboard listener to open; the
    # metrics port needs none.
    closed = render(chart, dashboard={"ingressFrom": peers}, serviceMonitor={"enabled": True, "scrapeNamespaceSelector": selector})
    assert one(closed, "NetworkPolicy", NAME)["spec"]["ingress"][2:] == [{"from": [{"namespaceSelector": selector}], **metrics}]


def check_settings(chart):
    objects = render(
        chart, **TOKEN, authSecretRef={"name": "telemetry-auth", "key": "secret"}, pepperSecretRef={"name": "pepper"},
        publicSummary={"enabled": True}, trustedProxyCIDRs=["10.0.0.0/8", "192.168.0.0/16"],
        ingestPow={"enabled": True, "claimBits": 0}, ingestSourceDailyLimit=0, serviceMonitor={"enabled": True, "labels": {"release": "prom"}},
        pdb={"enabled": True}, nodeSelector={"disk": "ssd"}, priorityClassName="low",
        resources={"limits": {"memory": "128Mi"}}, image={"registry": "registry.example/gameplane", "pullSecrets": [{"name": "pull"}]},
    )
    pod = one(objects, "Deployment", NAME)["spec"]["template"]["spec"]
    assert pod["nodeSelector"] == {"disk": "ssd"} and pod["priorityClassName"] == "low"
    assert pod["imagePullSecrets"] == [{"name": "pull"}]
    receiver = pod["containers"][0]
    assert receiver["resources"] == {"limits": {"memory": "128Mi"}}
    assert {"name": "dashboard", "containerPort": 8444} in receiver["ports"]
    env = {item["name"]: item.get("value", item.get("valueFrom")) for item in receiver["env"]}
    assert env["PUBLIC_SUMMARY"] == "true" and env["INGEST_POW"] == "true"
    # An explicit 0 is kept, not replaced by the default.
    assert env["INGEST_CLAIM_POW_BITS"] == "0" and env["INGEST_SOURCE_DAILY_LIMIT"] == "0"
    assert env["TRUSTED_PROXY_CIDRS"] == "10.0.0.0/8,192.168.0.0/16"
    assert env["AUTH_TOKEN"] == {"secretKeyRef": {"name": "telemetry-auth", "key": "secret"}}
    assert env["DASHBOARD_TOKEN"] == {"secretKeyRef": {"name": "receiver-dashboard", "key": "token"}}
    assert env["ID_PEPPER"] == {"secretKeyRef": {"name": "pepper", "key": "pepper"}}
    assert {"name": "dashboard", "port": 8444, "targetPort": "dashboard"} in one(objects, "Service", NAME)["spec"]["ports"]

    monitor = one(objects, "ServiceMonitor", NAME)
    assert monitor["metadata"]["labels"]["release"] == "prom"
    assert monitor["spec"]["selector"] == {"matchLabels": {"app.kubernetes.io/name": NAME}}
    endpoint = monitor["spec"]["endpoints"][0]
    assert endpoint["scheme"] == "https" and endpoint["tlsConfig"]["cert"] == {"secret": {"name": "gameplane-pki-monitoring", "key": "tls.crt"}}
    assert endpoint["port"] == "metrics" and "bearerTokenSecret" not in endpoint
    assert endpoint["relabelings"] == [{"targetLabel": "gameplane_component", "replacement": "telemetry-receiver"}]
    # The metrics port does not depend on the dashboard token.
    assert "ServiceMonitor" in [obj["kind"] for obj in render(chart, serviceMonitor={"enabled": True})]

    budget = one(objects, "PodDisruptionBudget", NAME)["spec"]
    assert budget == {"maxUnavailable": 1, "selector": {"matchLabels": {
        "app.kubernetes.io/name": NAME, "app.kubernetes.io/instance": NAME,
    }}}, budget


def main():
    with built(NAME) as chart:
        check_default(chart)
        check_volume(chart)
        check_refusals(chart)
        check_network_rules(chart)
        check_settings(chart)
    print("telemetry receiver add-on chart checks passed")


if __name__ == "__main__":
    main()
