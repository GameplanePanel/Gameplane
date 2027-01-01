"""CI-only render checks for the monitoring add-on chart (spec 058).

The chart renders what the main chart rendered while monitoring was three of
its settings: the same monitors, rules, dashboards and scrape rules, under the
same names, so dashboards, silences and alert routes keep working.
"""
from check_addon_lib import VERSION, base, beside, built, main_values, one, render as render_chart
from check_gateway import render as render_main

NAME = "gameplane-monitoring"
SCRAPE = {"matchLabels": {"kubernetes.io/metadata.name": "monitoring"}}
NAMED = {"scrapeNamespaceSelector": SCRAPE}


def render(chart, failure=None, release=NAME, **values):
    values.setdefault("serviceMonitors", NAMED)
    return render_chart(chart, base(**values), failure=failure, release=release)


def names(objects, *kinds):
    return sorted(obj["metadata"]["name"] for obj in objects if obj["kind"] in kinds)


def alerts(objects, name):
    return {rule["alert"] for group in one(objects, "PrometheusRule", name)["spec"]["groups"] for rule in group["rules"]}


def check_default(chart):
    objects = render(chart)
    assert names(objects, "ServiceMonitor") == ["gameplane-api", "gameplane-operator"]
    assert names(objects, "PodMonitor") == ["gameplane-agent", "gameplane-tunnel"]
    assert names(objects, "PrometheusRule") == ["gameplane-certificates", "gameplane-operator", "gameplane-platform", "gameplane-workloads"]
    assert names(objects, "ConfigMap") == [
        "gameplane-addon-monitoring", "gameplane-api-dashboard", "gameplane-fleet-dashboards", "gameplane-operator-dashboard",
        "gameplane-pki-parts-monitoring",
    ]
    assert names(objects, "Service") == ["gameplane-operator"]
    record = one(objects, "ConfigMap", "gameplane-addon-monitoring")["data"]
    assert record == {"version": VERSION, "schema": "1"}, record
    dashboard = one(objects, "ConfigMap", "gameplane-api-dashboard")
    assert dashboard["metadata"]["labels"]["grafana_dashboard"] == "1"
    assert {"GameplaneAPIDown", "GameplaneOperatorDown", "GameplaneDiskNearlyFull"} <= alerts(objects, "gameplane-platform")
    # SFTP and DNS bring the alert of their own target.
    assert not {"GameplaneSFTPDown", "GameplaneDNSHubDown"} & alerts(objects, "gameplane-platform")
    # Nothing here runs: no workload, no identity, no permission.
    assert {obj["kind"] for obj in objects} == {
        "ConfigMap", "NetworkPolicy", "PodMonitor", "PrometheusRule", "Service", "ServiceMonitor",
    }


def check_game_namespaces(chart):
    objects = render(chart)
    namespaces = ["gameplane-games", "more-games"]
    for monitor in ("gameplane-agent", "gameplane-tunnel"):
        pods = one(objects, "PodMonitor", monitor)
        # Beside the Secret with the certificate Prometheus presents.
        assert pods["metadata"]["namespace"] == "gameplane-system"
        assert pods["spec"]["namespaceSelector"] == {"matchNames": namespaces}
    for name, app, port in (("allow-prometheus-to-agent", "gameplane-game", 9090), ("allow-prometheus-to-tunnel", "gameplane-tunnel", 9092)):
        policies = [obj for obj in objects if obj["kind"] == "NetworkPolicy" and obj["metadata"]["name"] == name]
        assert [policy["metadata"]["namespace"] for policy in policies] == namespaces, policies
        for policy in policies:
            assert policy["spec"] == {
                "podSelector": {"matchLabels": {"app.kubernetes.io/name": app}}, "policyTypes": ["Ingress"],
                "ingress": [{"from": [{"namespaceSelector": SCRAPE}], "ports": [{"protocol": "TCP", "port": port}]}],
            }, policy
    # An install without network policies closes nothing, so nothing is opened.
    assert not names(render(chart, main=main_values(networkPolicies=False)), "NetworkPolicy")


def check_scrape_selector(chart):
    failure = "requires serviceMonitors.scrapeNamespaceSelector"
    render(chart, serviceMonitors={}, failure=failure)
    render(chart, serviceMonitors={"enabled": False})
    render(chart, serviceMonitors={}, main=main_values(networkPolicies=False))
    external = render(chart, serviceMonitors={"externallyManagedPolicy": True})
    assert not names(external, "NetworkPolicy") and names(external, "PodMonitor")


def check_switches(chart):
    monitors = render(chart, rules={"enabled": False}, dashboards={"enabled": False},
                      serviceMonitors={**NAMED, "labels": {"release": "prom"}})
    assert not names(monitors, "PrometheusRule") and names(monitors, "ConfigMap") == [
        "gameplane-addon-monitoring", "gameplane-pki-parts-monitoring",
    ]
    assert all(obj["metadata"]["labels"]["release"] == "prom" for obj in monitors if obj["kind"] in ("ServiceMonitor", "PodMonitor"))
    rules = render(chart, serviceMonitors={"enabled": False}, rules={"labels": {"release": "prom"}})
    assert not names(rules, "ServiceMonitor", "PodMonitor", "NetworkPolicy", "Service")
    assert all(obj["metadata"]["labels"]["release"] == "prom" for obj in rules if obj["kind"] == "PrometheusRule")
    # A target nobody scrapes would always look down.
    assert not {"GameplaneAPIDown", "GameplaneOperatorDown"} & alerts(rules, "gameplane-platform")


def check_install_shapes(chart):
    """The add-on follows the install record of every kind of install."""
    options = {"release": NAME}
    values = {"serviceMonitors": NAMED}
    standalone = beside(chart, render_main({"api": {"standalone": True}, "operator": {"enabled": False}}), values, **options)
    assert names(standalone, "ServiceMonitor") == ["gameplane-api"]
    assert not names(standalone, "PodMonitor", "PrometheusRule")
    remote = beside(chart, render_main({"api": {"enabled": False}}), values, **options)
    assert names(remote, "ServiceMonitor") == ["gameplane-operator"]
    assert "GameplaneAPIDown" not in alerts(remote, "gameplane-platform")
    assert "gameplane-api-dashboard" not in names(remote, "ConfigMap")
    render(chart, release="monitoring", failure=f'must be installed under the release name "{NAME}", not "monitoring"')
    render(chart, main=main_values(version="999.0.0"), failure="an add-on must have the same minor version as the main chart")


def check_main_chart():
    """The main chart renders no monitoring object, whatever is installed beside it."""
    objects = render_main()
    assert not names(objects, "ServiceMonitor", "PodMonitor", "PrometheusRule")
    assert not [obj for obj in objects if obj["metadata"]["name"].startswith("allow-prometheus-")]
    # SFTP has its own switches in its own chart.
    with built("gameplane-sftp") as sftp:
        options = {"release": "gameplane-sftp"}
        off = beside(sftp, objects, {"prometheusRule": {"enabled": True}}, **options)
        assert not names(off, "ServiceMonitor", "PrometheusRule"), "an alert without its target always fires"
        on = beside(sftp, objects, {"serviceMonitor": {"enabled": True}, "prometheusRule": {"enabled": True}}, **options)
        assert alerts(on, "gameplane-sftp") == {"GameplaneSFTPDown"}


def main():
    with built(NAME) as chart:
        check_default(chart)
        check_game_namespaces(chart)
        check_scrape_selector(chart)
        check_switches(chart)
        check_install_shapes(chart)
    check_main_chart()
    print("monitoring add-on chart checks passed")


if __name__ == "__main__":
    main()
