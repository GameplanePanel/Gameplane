"""CI-only render checks for the DNS add-on chart (spec 058, spec 046).

The chart renders what the main chart rendered while DNS was one of its
settings: the hub, one Deployment per enabled manager, their permissions and
network rules, under the same names, so an upgrade across the split finds its
certificates, identity, credentials and Service again.
"""
from check_addon_lib import VERSION, base, beside, built, main_values, one, render as render_chart
from check_gateway import render as render_main

NAME = "gameplane-dns"
PROVIDERS = ("cloudflare", "ovh", "hetzner", "rfc2136")
CONTROL = "gameplane-system-credentials"


def dns(*managers, **values):
    """Add-on values with the named managers on and what an offline render needs."""
    enabled = {name: {"enabled": True} for name in managers}
    for name, extra in values.pop("managers", {}).items():
        enabled[name] = {**enabled.get(name, {}), **extra}
    return {"clusterID": "cluster-a", "offlineCertificates": True, "managers": enabled, **values}


def render(chart, values, failure=None, release=NAME, **main):
    install = main_values(**{"controlPlaneNamespace": CONTROL, **main})
    return render_chart(chart, base(main=install, **values), failure=failure, release=release)


def names(objects, *kinds):
    return sorted(obj["metadata"]["name"] for obj in objects if obj["kind"] in kinds)


def pod(objects, name):
    return one(objects, "Deployment", name)["spec"]["template"]["spec"]


def egress_ports(objects, name):
    rules = one(objects, "NetworkPolicy", name)["spec"]["egress"]
    return [{(port["protocol"], port["port"]) for port in rule["ports"]} for rule in rules]


def check_each_manager(chart):
    for provider in (*PROVIDERS, "zone"):
        objects = render(chart, dns(provider))
        name = f"gameplane-dns-{provider}"
        assert names(objects, "Deployment") == sorted(["gameplane-dns-hub", name])
        assert names(objects, "Secret") == sorted(["gameplane-dns-ca", "gameplane-dns-hub-tls", f"{name}-tls"])
        namespace = f"{CONTROL}-dns" if provider == "zone" else f"{CONTROL}-dns-{provider}"
        assert names(objects, "Namespace") == sorted({f"{CONTROL}-dns", namespace})
        # Credentials, their namespaces and the identity outlive helm uninstall.
        for kept in [obj for obj in objects if obj["kind"] == "Namespace"] + [one(objects, "ConfigMap", "gameplane-dns-identity")]:
            assert kept["metadata"]["annotations"]["helm.sh/resource-policy"] == "keep", kept["metadata"]
        assert one(objects, "ConfigMap", "gameplane-dns-identity")["data"] == {"clusterID": "cluster-a"}
        args = pod(objects, name)["containers"][0]["args"]
        assert f"--provider={provider}" in args and f"--namespace={namespace}" in args, args
        hub = pod(objects, "gameplane-dns-hub")["containers"][0]["args"]
        assert [arg for arg in hub if arg.startswith("--manager-url=")] == [
            f"--manager-url={provider}=https://{name}.gameplane-system.svc:8443"], hub
        assert "--cluster-id=cluster-a" in hub and f"--namespace={CONTROL}" in hub, hub
        # Only a manager may read Secrets, and only in its own namespace.
        role = one(objects, "Role", f"gameplane-{name}-credentials")
        assert role["metadata"]["namespace"] == namespace
        assert role["rules"][0]["verbs"] == (["get"] if provider == "zone" else ["get", "delete"])
        hub_role = one(objects, "ClusterRole", "gameplane-dns-hub")
        assert not [rule for rule in hub_role["rules"] if "secrets" in rule["resources"]]
        assert one(objects, "ConfigMap", "gameplane-addon-dns")["data"] == {"version": VERSION, "schema": "1"}


def check_network_rules(chart):
    values = dns(*PROVIDERS, "zone", managers={"rfc2136": {"ports": [5353]}})
    objects = render(chart, values)
    parts = sorted(["gameplane-dns-hub", *(f"gameplane-dns-{name}" for name in (*PROVIDERS, "zone"))])
    assert names(objects, "NetworkPolicy") == parts
    for provider in ("cloudflare", "ovh", "hetzner"):
        rule = one(objects, "NetworkPolicy", f"gameplane-dns-{provider}")["spec"]["egress"][-1]
        assert rule["ports"] == [{"protocol": "TCP", "port": 443}]
        assert rule["to"][0]["ipBlock"]["except"] == ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"]
    assert egress_ports(objects, "gameplane-dns-rfc2136")[-1] == {("UDP", 5353), ("TCP", 5353)}
    assert egress_ports(objects, "gameplane-dns-zone")[-1] == {("UDP", 53), ("TCP", 53)}
    public = [rule for rule in one(objects, "NetworkPolicy", "gameplane-dns-zone")["spec"]["ingress"] if "from" not in rule]
    assert public == [{"ports": [{"protocol": "UDP", "port": 5353}, {"protocol": "TCP", "port": 5353}]}], public

    # The address ranges are the main install's own, read from its record.
    named = render(chart, dns("cloudflare"), apiServerCIDRs="192.0.2.1/32", kubeletCIDRs="198.51.100.0/24", privateCIDRs="203.0.113.0/24")
    policy = one(named, "NetworkPolicy", "gameplane-dns-cloudflare")["spec"]
    assert policy["ingress"][1]["from"] == [{"ipBlock": {"cidr": "198.51.100.0/24"}}]
    assert policy["egress"][1]["to"] == [{"ipBlock": {"cidr": "192.0.2.1/32"}}]
    assert policy["egress"][2]["to"][0]["ipBlock"]["except"] == ["203.0.113.0/24"]
    always = render(chart, dns("cloudflare"), ciliumPolicies="always")
    assert names(always, "CiliumNetworkPolicy") == ["gameplane-dns-cloudflare-apiserver-cilium", "gameplane-dns-hub-apiserver-cilium"]
    assert not names(objects, "CiliumNetworkPolicy")
    assert not names(render(chart, dns("cloudflare"), networkPolicies=False, ciliumPolicies="always"), "NetworkPolicy", "CiliumNetworkPolicy")


def check_zone_service(chart):
    balanced = one(render(chart, dns("zone", managers={"zone": {"loadBalancerIP": "192.0.2.53"}})), "Service", "gameplane-dns-zone-dns")
    assert balanced["spec"]["type"] == "LoadBalancer" and balanced["spec"]["loadBalancerIP"] == "192.0.2.53"
    assert balanced["spec"]["externalTrafficPolicy"] == "Local"
    node = one(render(chart, dns("zone", managers={"zone": {"serviceType": "NodePort", "nodePort": 30053}})), "Service", "gameplane-dns-zone-dns")
    assert node["spec"]["type"] == "NodePort" and {port["nodePort"] for port in node["spec"]["ports"]} == {30053}
    render(chart, dns("zone", managers={"zone": {"nodePort": 30053}}), failure="managers.zone.nodePort applies only to serviceType NodePort")
    render(chart, dns("zone", managers={"zone": {"serviceType": "NodePort", "loadBalancerIP": "192.0.2.53"}}),
           failure="managers.zone.loadBalancerIP applies only to serviceType LoadBalancer")


def check_who_manages_zones(chart):
    """The panel's own API, or the central panel's identity on a remote cluster."""
    central = [{"kind": "ServiceAccount", "name": "central-panel", "namespace": "gameplane-system"}]
    local = render(chart, dns("cloudflare", panelSubjects=central))
    assert one(local, "ClusterRoleBinding", "gameplane-api-dns")["subjects"] == [
        {"kind": "ServiceAccount", "name": "gameplane-api", "namespace": "gameplane-system"}]
    assert one(local, "Role", "gameplane-api-dns")["metadata"]["namespace"] == CONTROL
    credentials = [obj for obj in local if obj["kind"] == "Role" and obj["metadata"]["name"] == "gameplane-api-dns-credentials"]
    assert {role["metadata"]["namespace"] for role in credentials} == {f"{CONTROL}-dns", f"{CONTROL}-dns-cloudflare"}

    remote_main = render_main({"api": {"enabled": False}})
    remote = beside(chart, remote_main, dns("cloudflare", panelSubjects=central), release=NAME)
    assert one(remote, "ClusterRoleBinding", "gameplane-api-dns")["subjects"] == central
    unmanaged = beside(chart, remote_main, dns("cloudflare"), release=NAME)
    assert "gameplane-api-dns" not in names(unmanaged, "ClusterRole", "Role")


def check_images(chart):
    objects = render(chart, dns("cloudflare", hub={"image": {"tag": "hub-tag"}}, managerImage={"repository": "mirror.example/manager"}))
    assert pod(objects, "gameplane-dns-hub")["containers"][0]["image"] == "registry.example/gameplane/dns-hub:hub-tag"
    # A chart from a checkout runs the edge images unless a tag is given.
    assert pod(objects, "gameplane-dns-cloudflare")["containers"][0]["image"] == "mirror.example/manager:edge"
    plain = pod(render(chart, dns("cloudflare")), "gameplane-dns-cloudflare")["containers"][0]
    assert (plain["image"], plain["imagePullPolicy"]) == ("registry.example/gameplane/dns-manager:edge", "Always"), plain
    pinned = render(chart, dns("cloudflare", image={"registry": "registry.example/gameplane", "tag": VERSION}))
    pinned = pod(pinned, "gameplane-dns-cloudflare")["containers"][0]
    assert (pinned["image"], pinned["imagePullPolicy"]) == (f"registry.example/gameplane/dns-manager:{VERSION}", "IfNotPresent"), pinned


def check_monitoring(chart):
    scrape = {"matchLabels": {"kubernetes.io/metadata.name": "monitoring"}}
    objects = render(chart, dns("cloudflare", serviceMonitor={"enabled": True, "labels": {"release": "prom"}, "scrapeNamespaceSelector": scrape},
                                prometheusRule={"enabled": True}))
    assert one(objects, "ServiceMonitor", "gameplane-dns-hub")["metadata"]["labels"]["release"] == "prom"
    assert one(objects, "PrometheusRule", NAME)["spec"]["groups"][0]["rules"][0]["alert"] == "GameplaneDNSHubDown"
    ingress = one(objects, "NetworkPolicy", "gameplane-dns-hub")["spec"]["ingress"]
    assert {"from": [{"namespaceSelector": scrape}], "ports": [{"protocol": "TCP", "port": 8443}]} in ingress
    assert not names(render(chart, dns("cloudflare", prometheusRule={"enabled": True})), "ServiceMonitor", "PrometheusRule"), (
        "an alert without its target always fires")


def check_refusals(chart):
    render(chart, dns(), failure="gameplane-dns requires at least one manager")
    render(chart, {**dns("cloudflare"), "clusterID": ""}, failure="gameplane-dns needs a cluster identity")
    render(chart, {**dns("cloudflare"), "clusterID": "Not_A_Label"}, failure="clusterID")
    # New certificates on every render would restart every DNS pod.
    render(chart, {**dns("cloudflare"), "offlineCertificates": False}, failure="set offlineCertificates=true")
    render(chart, dns("cloudflare"), controlPlaneNamespace="", failure="main.controlPlaneNamespace is required for a render without a cluster")
    render(chart, dns("cloudflare"), operatorEnabled=False, failure="needs the Gameplane operator")
    render(chart, dns("cloudflare"), release="dns", failure=f'must be installed under the release name "{NAME}", not "dns"')
    render(chart, dns("cloudflare"), gamesNamespaces=f"gameplane-games,{CONTROL}-dns", failure="is already used by Gameplane for something else")
    render(chart, dns("cloudflare"), controlPlaneNamespace="c" * 60, failure="is longer than 63 characters")


def check_main_chart():
    """The main chart renders nothing for DNS and passes the operator no switch for it."""
    objects = render_main()
    assert not [obj for obj in objects if obj["metadata"]["name"].startswith("gameplane-dns") or obj["metadata"]["name"].endswith("-api-dns")]
    assert "--dns-enabled" not in pod(objects, "gameplane-operator")["containers"][0]["args"]


def main():
    with built(NAME) as chart:
        check_each_manager(chart)
        check_network_rules(chart)
        check_zone_service(chart)
        check_who_manages_zones(chart)
        check_images(chart)
        check_monitoring(chart)
        check_refusals(chart)
    check_main_chart()
    print("DNS add-on chart checks passed")


if __name__ == "__main__":
    main()
