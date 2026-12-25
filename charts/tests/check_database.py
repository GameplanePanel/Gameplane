"""CI-only checks for the panel database choice and the bundled PostgreSQL (spec 055)."""
from pathlib import Path
import subprocess
import tempfile

from check_gateway import CHART, one, render

CNPG = ("postgresql.cnpg.io/v1", "postgresql.cnpg.io/v1/DatabaseRole")
# A k3s HelmChart embeds the packaged chart, base64-encoded, in an annotation
# that Kubernetes limits to 262,144 bytes: 196,608 bytes before encoding.
PACKAGE_LIMIT = 196_608
BUNDLED = {"api": {"db": {"driver": "postgres"}}}
STANDALONE = {"api": {"standalone": True}, "operator": {"enabled": False}}


def merged(*layers):
    """Merge nested value dicts; later layers win."""
    result = {}
    for layer in layers:
        for key, value in layer.items():
            if isinstance(value, dict) and isinstance(result.get(key), dict):
                result[key] = merged(result[key], value)
            else:
                result[key] = value
    return result


def kinds(objects, kind):
    return [obj for obj in objects if obj["kind"] == kind]


def api_container(objects):
    deployment = one(objects, "Deployment", "gameplane-api")
    containers = deployment["spec"]["template"]["spec"]["containers"]
    return deployment, next(c for c in containers if c["name"] == "api")


def env(container, name):
    return next((e for e in container["env"] if e["name"] == name), None)


def check_other_databases_get_no_cluster():
    """SQLite and an own PostgreSQL server render no bundled database."""
    own_secret = {"api": {"db": {"driver": "postgres", "existingSecret": "own-db"}}}
    own_dsn = {"api": {"db": {"driver": "postgres", "dsn": "postgres://panel@db.example/panel"}}}
    for values in ({}, own_secret, own_dsn, merged(BUNDLED, {"api": {"enabled": False}}), merged(STANDALONE, own_secret)):
        objects = render(values, api_versions=CNPG)
        assert not kinds(objects, "Cluster"), values
        assert not [o for o in kinds(objects, "NetworkPolicy") if o["metadata"]["name"] == "gameplane-db"], values
        if values.get("api", {}).get("enabled") is False:
            continue
        deployment, container = api_container(objects)
        assert env(container, "PGSSLMODE") is None and env(container, "PGSSLROOTCERT") is None, values
        assert "db-ca" not in [v["name"] for v in deployment["spec"]["template"]["spec"]["volumes"]], values

    _, container = api_container(render(own_secret))
    ref = env(container, "GAMEPLANE_DB_DSN")["valueFrom"]["secretKeyRef"]
    assert ref == {"name": "own-db", "key": "dsn"}, ref
    _, container = api_container(render(own_dsn))
    assert env(container, "GAMEPLANE_DB_DSN")["value"] == "postgres://panel@db.example/panel"
    _, container = api_container(render({}))
    assert "--db-driver=sqlite" in container["args"]


def check_bundled_database(base):
    """driver=postgres without a connection creates the database and wires the API to it."""
    objects = render(merged(base, BUNDLED), api_versions=CNPG)
    cluster = one(objects, "Cluster", "gameplane-db")
    assert cluster["apiVersion"] == "postgresql.cnpg.io/v1"
    assert cluster["metadata"]["namespace"] == "gameplane-system"
    annotations = cluster["metadata"]["annotations"]
    assert annotations["helm.sh/resource-policy"] == "keep", annotations
    assert annotations["gameplane.local/postgres-major"] == "18", annotations
    spec = cluster["spec"]
    assert spec["instances"] == 3 and spec["enablePDB"] is True
    assert spec["enableSuperuserAccess"] is False
    assert spec["imageName"].startswith("ghcr.io/cloudnative-pg/postgresql:18.") and "@sha256:" in spec["imageName"], spec["imageName"]
    assert spec["postgresql"]["synchronous"] == {"method": "any", "number": 1, "dataDurability": "required"}
    assert spec["postgresql"]["parameters"]["max_slot_wal_keep_size"] == "1GB"
    assert spec["affinity"]["podAntiAffinityType"] == "preferred"
    assert spec["storage"] == {"size": "4Gi"}, spec["storage"]

    deployment, container = api_container(objects)
    assert "--db-driver=postgres" in container["args"]
    assert not [a for a in container["args"] if a.startswith("--db-dsn")], container["args"]
    assert env(container, "GAMEPLANE_DB_DSN")["valueFrom"]["secretKeyRef"] == {"name": "gameplane-db-app", "key": "uri"}
    assert env(container, "PGSSLMODE")["value"] == "verify-full"
    ca_path = env(container, "PGSSLROOTCERT")["value"]
    mount = next(m for m in container["volumeMounts"] if m["name"] == "db-ca")
    assert ca_path == mount["mountPath"] + "/ca.crt" and mount["readOnly"] is True and "subPath" not in mount, mount
    volume = next(v for v in deployment["spec"]["template"]["spec"]["volumes"] if v["name"] == "db-ca")
    # The CA Secret also holds ca.key: only the certificate may reach the Pod.
    assert volume["secret"] == {"secretName": "gameplane-db-ca", "items": [{"key": "ca.crt", "path": "ca.crt"}]}, volume

    policy = one(objects, "NetworkPolicy", "gameplane-db")
    assert policy["spec"]["podSelector"] == {"matchLabels": {"cnpg.io/cluster": "gameplane-db"}}
    assert policy["spec"]["policyTypes"] == ["Ingress"]
    ports = {port["port"] for rule in policy["spec"]["ingress"] for port in rule["ports"]}
    assert ports == {5432, 8000}, ports
    api_rule = policy["spec"]["ingress"][0]
    assert api_rule["from"] == [{"podSelector": {"matchLabels": {"app.kubernetes.io/name": "gameplane-api"}}}], api_rule
    assert [port["port"] for port in api_rule["ports"]] == [5432]

    scrape = {"matchLabels": {"kubernetes.io/metadata.name": "monitoring"}}
    monitored = render(merged(base, BUNDLED, {"serviceMonitors": {"enabled": True, "scrapeNamespaceSelector": scrape}}),
                       api_versions=CNPG + ("monitoring.coreos.com/v1",))
    metrics_rule = one(monitored, "NetworkPolicy", "gameplane-db")["spec"]["ingress"][-1]
    assert metrics_rule == {"from": [{"namespaceSelector": scrape}], "ports": [{"protocol": "TCP", "port": 9187}]}, metrics_rule
    ports = {port["port"] for rule in one(monitored, "NetworkPolicy", "gameplane-db")["spec"]["ingress"] for port in rule["ports"]}
    assert ports == {5432, 8000, 9187}, ports


def check_copies():
    """Write confirmation and the disruption budget follow the number of copies."""
    expected = {1: (False, None), 2: (True, "preferred"), 3: (True, "required"), 5: (True, "required")}
    for instances, (pdb, durability) in expected.items():
        values = merged(BUNDLED, {"api": {"db": {"bundled": {"instances": instances}}}})
        spec = one(render(values, api_versions=CNPG), "Cluster", "gameplane-db")["spec"]
        assert spec["instances"] == instances and spec["enablePDB"] is pdb, (instances, spec)
        synchronous = spec["postgresql"].get("synchronous")
        assert (synchronous or {}).get("dataDurability") == durability, (instances, synchronous)
    for bad in (0, -1, "three", 1.5):
        render(merged(BUNDLED, {"api": {"db": {"bundled": {"instances": bad}}}}), api_versions=CNPG,
               failure="api.db.bundled.instances must be a whole number, 1 or more")


def check_settings():
    """Storage, placement, version and the Argo CD profile reach the Cluster."""
    bundled = {"postgresVersion": "17", "storage": {"size": "10Gi", "storageClassName": "fast"},
               "resources": {"requests": {"cpu": "1", "memory": "1Gi"}},
               "nodeSelector": {"pool": "db"}, "tolerations": [{"key": "db", "operator": "Exists"}]}
    cluster = one(render(merged(BUNDLED, {"api": {"db": {"bundled": bundled}}}), api_versions=CNPG), "Cluster", "gameplane-db")
    spec = cluster["spec"]
    assert spec["storage"] == {"size": "10Gi", "storageClass": "fast"}, spec["storage"]
    assert spec["resources"]["requests"] == bundled["resources"]["requests"]
    assert spec["affinity"]["nodeSelector"] == {"pool": "db"} and spec["affinity"]["tolerations"] == bundled["tolerations"]
    assert ":17." in spec["imageName"] and cluster["metadata"]["annotations"]["gameplane.local/postgres-major"] == "17"

    render(merged(BUNDLED, {"api": {"db": {"bundled": {"postgresVersion": "12"}}}}), api_versions=CNPG,
           failure='api.db.bundled.postgresVersion "12" is not supported. Supported: 17, 18')
    render({"api": {"db": {"driver": "mysql"}}}, failure="api.db.driver must be sqlite or postgres")

    # Values stored by an older release have no bundled block.
    stored = {"api": {"db": {"driver": "postgres", "dsn": "file:/data/gameplane.db?_pragma=journal_mode(WAL)", "bundled": None}}}
    assert one(render(stored, api_versions=CNPG), "Cluster", "gameplane-db")["spec"]["instances"] == 3

    argo = {"argoCD": {"enabled": True}, "crds": {"autoApply": {"enabled": False}},
            "api": {"agentMTLS": {"caSecretRef": {"name": "agent-ca"}, "clientCertRef": {"name": "agent-client"}}}}
    cluster = one(render(merged(argo, BUNDLED), api_versions=CNPG + ("admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy",
                                                                 "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding")),
                  "Cluster", "gameplane-db")
    assert cluster["metadata"]["annotations"]["argocd.argoproj.io/sync-options"] == "Prune=false,Delete=false"


def check_cloudnativepg_requirement():
    """A cluster with CloudNativePG older than 1.30 stops the render; an offline render without API versions passes."""
    message = "The panel database needs CloudNativePG 1.30 or newer"
    render(BUNDLED, api_versions=("postgresql.cnpg.io/v1",), failure=message)
    assert one(render(BUNDLED), "Cluster", "gameplane-db")
    # SQLite never needs it.
    render({}, api_versions=("postgresql.cnpg.io/v1",))


def check_postgres_ha():
    """Several API replicas accept the bundled database in place of an own Secret."""
    ha = {"api": {"postgresHA": {"enabled": True}, "replicas": 2}}
    objects = render(merged(BUNDLED, ha), api_versions=CNPG)
    assert one(objects, "Deployment", "gameplane-api")["spec"]["replicas"] == 2
    render(merged(ha, {"api": {"db": {"driver": "postgres", "dsn": "postgres://panel@db.example/panel"}}}),
           failure="api.postgresHA.enabled requires native API mode")


def check_package_size():
    """The packaged chart must still fit a k3s HelmChart."""
    with tempfile.TemporaryDirectory() as directory:
        result = subprocess.run(["helm", "package", str(CHART), "--destination", directory],
                                capture_output=True, text=True, check=False)
        assert result.returncode == 0, result.stderr
        size = next(Path(directory).glob("gameplane-*.tgz")).stat().st_size
    assert size <= PACKAGE_LIMIT, f"packaged chart is {size} bytes, limit {PACKAGE_LIMIT}"


def main():
    check_other_databases_get_no_cluster()
    check_bundled_database({})
    check_bundled_database(STANDALONE)
    check_copies()
    check_settings()
    check_cloudnativepg_requirement()
    check_postgres_ha()
    check_package_size()


if __name__ == "__main__":
    main()
