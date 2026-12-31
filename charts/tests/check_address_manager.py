"""CI-only checks for the address manager record and its read-only pool permission."""
from check_gateway import one, render

NAME = "gameplane-address-manager"
METALLB = {"apiGroups": ["metallb.io"], "resources": ["ipaddresspools"], "verbs": ["get", "list"]}
CILIUM = {"apiGroups": ["cilium.io"], "resources": ["ciliumloadbalancerippools"], "verbs": ["get", "list"]}


def pool_rules(objects):
    """Every pool rule of the release that is not the operator's own."""
    return [rule for obj in objects if obj["kind"] in ("Role", "ClusterRole") and "operator" not in obj["metadata"]["name"]
            for rule in obj.get("rules") or [] if {"metallb.io", "cilium.io"} & set(rule.get("apiGroups") or [])]


def check_manager(operator, data, rules):
    objects = render({"operator": operator} if operator else None)
    record = one(objects, "ConfigMap", NAME)
    assert record["data"] == data, record["data"]
    # The API reads both records from the same namespace.
    assert record["metadata"]["namespace"] == one(objects, "ConfigMap", "gameplane-security-settings")["metadata"]["namespace"]
    assert pool_rules(objects) == rules, pool_rules(objects)
    granted = one(objects, "ClusterRole", "gameplane-api-read")["rules"]
    assert all(rule in granted for rule in rules)


if __name__ == "__main__":
    check_manager(None, {"manager": "none", "metalLBNamespace": "metallb-system"}, [])
    check_manager({"addressManager": "metallb", "metalLBNamespace": "lb"}, {"manager": "metallb", "metalLBNamespace": "lb"}, [METALLB])
    check_manager({"addressManager": "cilium"}, {"manager": "cilium", "metalLBNamespace": "metallb-system"}, [CILIUM])
    # Values that an older --reuse-values release misses.
    check_manager({"addressManager": "metallb", "metalLBNamespace": None}, {"manager": "metallb", "metalLBNamespace": "metallb-system"}, [METALLB])

    # An operator-only cluster keeps the record next to its own operator.
    remote = render({"api": {"enabled": False}, "web": {"enabled": False}, "operator": {"addressManager": "metallb"}})
    assert one(remote, "ConfigMap", NAME)["metadata"]["namespace"] == one(remote, "ConfigMap", "gameplane-security-settings")["metadata"]["namespace"]
    assert not pool_rules(remote)
