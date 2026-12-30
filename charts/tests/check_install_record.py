"""CI-only checks for the install record of the main chart (spec 058).

The ConfigMap gameplane-install tells add-on charts the shape of the main
install. It must be present in every profile, describe that profile, and hold
no secret. The same renders check that the API and the operator mount the
add-on presence records as optional volumes.
"""
from check_gateway import one, render

KEYS = {
    "version", "gamesNamespaces", "networkPolicies", "apiEnabled", "operatorEnabled", "standalone",
    "imageRegistry", "imageTag", "imagePullSecrets", "podSecurityVersion", "clusterID", "databaseInstances", "databaseBackup",
}
ADDONS = ["dns", "sftp", "mcp-server", "audit-syslog-bridge", "telemetry-receiver", "monitoring", "node-diagnostics"]


def record(objects, namespace="gameplane-system"):
    config = one(objects, "ConfigMap", "gameplane-install")
    assert config["metadata"]["namespace"] == namespace
    assert set(config["data"]) == KEYS, sorted(config["data"])
    assert all(isinstance(value, str) for value in config["data"].values()), config["data"]
    return config["data"]


def addon_mounts(objects, kind, name, container):
    """Return the add-on names a workload mounts, after checking each mount."""
    spec = one(objects, kind, name)["spec"]["template"]["spec"]
    volumes = {v["name"]: v for v in spec["volumes"] if v["name"].startswith("addon-")}
    mounts = {m["name"]: m for m in next(c for c in spec["containers"] if c["name"] == container)["volumeMounts"]
              if m["name"].startswith("addon-")}
    assert set(volumes) == set(mounts), (sorted(volumes), sorted(mounts))
    for volume_name, volume in volumes.items():
        addon = volume_name.removeprefix("addon-")
        # Optional: the pod starts whether or not the add-on is installed.
        assert volume["configMap"] == {"name": f"gameplane-addon-{addon}", "optional": True}, volume
        mount = mounts[volume_name]
        assert mount["mountPath"] == f"/etc/gameplane/addons/{addon}" and mount["readOnly"] is True, mount
        # A subPath mount is never updated by the kubelet.
        assert "subPath" not in mount, mount
    return sorted(a.removeprefix("addon-") for a in volumes)


def main():
    default = render()
    data = record(default)
    assert data["gamesNamespaces"] == "gameplane-games"
    assert (data["apiEnabled"], data["operatorEnabled"], data["standalone"]) == ("true", "true", "false")
    assert data["networkPolicies"] == "true"
    assert data["imageRegistry"] == "ghcr.io/gameplanepanel/gameplane"
    assert data["imageTag"] == "dev", "an install that pins a tag passes it on to its add-ons"
    assert data["imagePullSecrets"] == ""
    assert data["podSecurityVersion"] == "v1.34"
    assert data["clusterID"] == ""
    # No bundled database: the monitoring add-on renders nothing for one.
    assert (data["databaseInstances"], data["databaseBackup"]) == ("0", "false")
    assert addon_mounts(default, "Deployment", "gameplane-api", "api") == sorted(ADDONS)
    assert addon_mounts(default, "Deployment", "gameplane-operator", "manager") == ["dns", "node-diagnostics"]

    custom = record(render({
        "gamesNamespace": "games-a", "operator": {"gameNamespaces": ["games-b", "games-a"]},
        "networkPolicies": {"enabled": False}, "image": {"registry": "mirror.example/gameplane", "pullSecrets": [{"name": "mirror"}, {"name": "spare"}]},
        "podSecurity": {"version": "v1.33"},
    }, namespace="panel"), namespace="panel")
    assert custom["gamesNamespaces"] == "games-a,games-b", custom["gamesNamespaces"]
    assert custom["networkPolicies"] == "false"
    assert custom["imageRegistry"] == "mirror.example/gameplane"
    assert custom["imagePullSecrets"] == "mirror,spare"
    assert custom["podSecurityVersion"] == "v1.33"

    standalone_objects = render({"api": {"standalone": True}, "operator": {"enabled": False}})
    standalone = record(standalone_objects)
    assert (standalone["apiEnabled"], standalone["operatorEnabled"], standalone["standalone"]) == ("true", "false", "true")
    # A standalone panel's API has no access to Kubernetes: the mounts are how it sees add-ons.
    assert addon_mounts(standalone_objects, "Deployment", "gameplane-api", "api") == sorted(ADDONS)

    print("install record chart checks passed")


if __name__ == "__main__":
    main()
