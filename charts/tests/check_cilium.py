"""CI-only checks for Cilium's API server policies and in-cluster peers."""
import copy
import json

from check_gateway import one, render, settings


CILIUM = "cilium.io/v2/CiliumNetworkPolicy"
GAMES = "allow-games-to-apiserver-cilium"
PLAYIT = "allow-playit-tunnel-to-apiserver-cilium"
PKI = "gameplane-pki-cilium"


def peer(namespace, app):
    return {"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": namespace}},
            "podSelector": {"matchLabels": {"app.kubernetes.io/name": app}}}


def cilium(values=None, **kwargs):
    return {o["metadata"]["name"]: o for o in render(values, **kwargs) if o["kind"] == "CiliumNetworkPolicy"}


def check_api_server():
    detected = cilium(api_versions=(CILIUM,))
    assert set(detected) == {GAMES, PLAYIT, PKI}, set(detected)
    for name, policy in detected.items():
        assert policy["metadata"]["namespace"] == ("gameplane-system" if name == PKI else "gameplane-games")
        assert policy["spec"]["egress"] == [{"toEntities": ["kube-apiserver"], "toPorts": [
            {"ports": [{"port": "443", "protocol": "TCP"}, {"port": "6443", "protocol": "TCP"}]}]}]
        assert "ingress" not in policy["spec"]
    assert detected[GAMES]["spec"]["endpointSelector"] == {"matchExpressions": [
        {"key": "app.kubernetes.io/name", "operator": "In", "values": ["gameplane-game", "gameplane-waker"]}]}
    assert detected[PKI]["spec"]["endpointSelector"]["matchLabels"]["app.kubernetes.io/name"] == "gameplane-pki"

    # Without Cilium, or when told not to, nothing changes. An offline render can force them.
    assert not cilium()
    assert not cilium({"networkPolicies": {"ciliumPolicies": "never"}}, api_versions=(CILIUM,))
    assert not cilium({"networkPolicies": {"enabled": False}}, api_versions=(CILIUM,))
    assert set(cilium({"networkPolicies": {"ciliumPolicies": "always"}})) == {GAMES, PLAYIT, PKI}
    for invalid in ("yes", False):
        render({"networkPolicies": {"ciliumPolicies": invalid}}, failure="must be auto, always or never")

    # The remote gateway carries its own API server rule.
    remote = cilium({"gateway": settings()}, api_versions=(CILIUM,))
    assert remote["gameplane-gateway-apiserver-cilium"]["metadata"]["namespace"] == "gameplane-system"


def check_peers():
    gateway, repository = peer("mc", "mc-router"), peer("garage", "garage")
    objects = render({"networkPolicies": {"gameIngress": {"peerSelectors": [gateway]},
                                          "backupEgress": {"peerSelectors": [repository]}}})
    anywhere = {"ipBlock": {"cidr": "0.0.0.0/0"}}
    assert one(objects, "NetworkPolicy", "allow-sentinel-ingress")["spec"]["ingress"][0]["from"] == [anywhere, gateway]
    assert one(objects, "NetworkPolicy", "allow-backup-restore-egress")["spec"]["egress"][0]["to"] == [anywhere, repository]
    args = one(objects, "Deployment", "gameplane-operator")["spec"]["template"]["spec"]["containers"][0]["args"]
    flag = "--game-ingress-from-selector="
    assert [json.loads(a[len(flag):]) for a in args if a.startswith(flag)] == [gateway]

    # An empty selector matches everything, so a typo must not render.
    for key in ("gameIngress", "backupEgress"):
        for field in ("namespaceSelector", "podSelector"):
            for bad in ({}, None):
                invalid = copy.deepcopy(gateway)
                invalid[field] = bad
                render({"networkPolicies": {key: {"peerSelectors": [invalid]}}}, failure="that are not empty")
            invalid = copy.deepcopy(gateway)
            del invalid[field]
            render({"networkPolicies": {key: {"peerSelectors": [invalid]}}}, failure="requires exactly")
        render({"networkPolicies": {key: {"peerSelectors": [{**gateway, "ipBlock": {"cidr": "0.0.0.0/0"}}]}}},
               failure="requires exactly")


def check_tenant_repository():
    """With tenantIsolation a repository named by label must not open every address."""
    repository = peer("garage", "garage")
    network = {"strict": True, "tenantIsolation": True, "kubeletCIDRs": ["192.0.2.10/32"],
               "apiServerCIDRs": ["198.51.100.20/32"], "gameEgress": {"enabled": False},
               "backupEgress": {"peerSelectors": [repository]}}
    objects = render({"networkPolicies": network}, api_versions=(CILIUM,))
    assert one(objects, "NetworkPolicy", "allow-backup-restore-egress")["spec"]["egress"][0]["to"] == [repository]
    # Administrators supply relay policies themselves there.
    assert {o["metadata"]["name"] for o in objects if o["kind"] == "CiliumNetworkPolicy"} == {GAMES, PKI}
    network["backupEgress"] = {"peerSelectors": []}
    render({"networkPolicies": network}, failure="requires explicit backupEgress.toCIDRs or peerSelectors")


if __name__ == "__main__":
    check_api_server()
    check_peers()
    check_tenant_repository()
