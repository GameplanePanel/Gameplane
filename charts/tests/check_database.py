"""CI-only checks for the panel database choice and the bundled PostgreSQL (spec 055)."""
import os
import pathlib
import re
import shutil
import subprocess
import tempfile

from check_gateway import CHART, one, render

CNPG = ("postgresql.cnpg.io/v1", "postgresql.cnpg.io/v1/DatabaseRole")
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
        assert not [o for o in kinds(objects, "ValidatingAdmissionPolicy") if o["metadata"]["name"].startswith("database-version.")], values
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
    # Nobody asked for a version, so the policy lets none replace the running one.
    assert "gameplane.local/requested-major" not in annotations, annotations
    name = "database-version.gameplane.gameplane-system"
    policy = one(objects, "ValidatingAdmissionPolicy", name)["spec"]
    assert policy["failurePolicy"] == "Fail"
    assert policy["matchConstraints"]["resourceRules"] == [{
        "apiGroups": ["postgresql.cnpg.io"], "apiVersions": ["*"], "operations": ["UPDATE"],
        "resources": ["clusters"], "resourceNames": ["gameplane-db"], "scope": "Namespaced"}]
    assert "gameplane.local/requested-major" in policy["validations"][0]["expression"]
    binding = one(objects, "ValidatingAdmissionPolicyBinding", name)["spec"]
    assert binding["policyName"] == name and binding["validationActions"] == ["Deny"]
    assert binding["matchResources"]["namespaceSelector"] == {"matchLabels": {"kubernetes.io/metadata.name": "gameplane-system"}}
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
    # Kept with the database on uninstall, and CloudNativePG only from its namespace.
    assert policy["metadata"]["annotations"]["helm.sh/resource-policy"] == "keep", policy["metadata"]
    operator = [peer for rule in policy["spec"]["ingress"] for peer in rule["from"] if "namespaceSelector" in peer]
    assert operator == [{
        "namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": "cnpg-system"}},
        "podSelector": {"matchLabels": {"app.kubernetes.io/name": "cloudnative-pg"}},
    }], operator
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
    assert one(monitored, "PodMonitor", "gameplane-db")
    # With monitors on and no namespace named, the metrics port stays closed,
    # and nothing that needs those metrics is rendered.
    unnamed = render(merged(base, BUNDLED, {"serviceMonitors": {"enabled": True}, "networkPolicies": {"enabled": False},
                                            "prometheusRules": {"enabled": True}}),
                     api_versions=CNPG + ("monitoring.coreos.com/v1",))
    ports = {port["port"] for rule in one(unnamed, "NetworkPolicy", "gameplane-db")["spec"]["ingress"] for port in rule["ports"]}
    assert ports == {5432, 8000}, ports
    assert not [d for d in unnamed if d["kind"] == "PodMonitor" and d["metadata"]["name"] == "gameplane-db"]
    alerts = [rule["alert"] for group in one(unnamed, "PrometheusRule", "gameplane-database")["spec"]["groups"] for rule in group["rules"]]
    assert alerts and "GameplaneDatabaseCopiesMissing" not in alerts, alerts
    # Scrape policies the administrator brings open nothing here, and keep the alerts.
    external = render(merged(base, BUNDLED, {"serviceMonitors": {"enabled": True, "externallyManagedPolicy": True},
                                             "prometheusRules": {"enabled": True}}),
                      api_versions=CNPG + ("monitoring.coreos.com/v1",))
    ports = {port["port"] for rule in one(external, "NetworkPolicy", "gameplane-db")["spec"]["ingress"] for port in rule["ports"]}
    assert ports == {5432, 8000}, ports
    assert one(external, "PodMonitor", "gameplane-db")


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
    assert cluster["metadata"]["annotations"]["gameplane.local/requested-major"] == "17"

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


def job_pod(objects, name):
    return one(objects, "CronJob", name)["spec"]["jobTemplate"]["spec"]["template"]["spec"]


def check_backups(base):
    """Backups are on by default, on their own kept volume, with a suspended restore and no Kubernetes token."""
    objects = render(merged(base, BUNDLED), api_versions=CNPG)
    claim = one(objects, "PersistentVolumeClaim", "gameplane-db-backups")
    assert claim["metadata"]["annotations"]["helm.sh/resource-policy"] == "keep"
    assert claim["spec"]["resources"]["requests"]["storage"] == "2Gi"
    backup, restore = one(objects, "CronJob", "gameplane-db-backup"), one(objects, "CronJob", "gameplane-db-restore")
    assert backup["spec"]["schedule"] == "17 3 * * *" and backup["spec"]["suspend"] is False
    assert backup["spec"]["concurrencyPolicy"] == "Forbid"
    assert restore["spec"]["suspend"] is True
    # An offline render cannot know that the database is new: no job that runs at once.
    assert not [job for job in kinds(objects, "Job") if job["metadata"]["name"].startswith("gameplane-db-")]
    image = one(objects, "Cluster", "gameplane-db")["spec"]["imageName"]
    for name, steps in (("gameplane-db-backup", ["all"]), ("gameplane-db-restore", ["restore"])):
        pod = job_pod(objects, name)
        assert pod["automountServiceAccountToken"] is False and pod["restartPolicy"] == "Never"
        assert pod["securityContext"]["runAsUser"] == 26 and pod["securityContext"]["runAsNonRoot"] is True
        assert [c["name"] for c in pod["containers"]] == steps and "initContainers" not in pod, pod
        for container in pod["containers"]:
            assert container["image"] == image, container["image"]
            assert container["securityContext"] == {"allowPrivilegeEscalation": False, "readOnlyRootFilesystem": True,
                                                    "capabilities": {"drop": ["ALL"]}}
            assert env(container, "DSN")["valueFrom"]["secretKeyRef"] == {"name": "gameplane-db-app", "key": "uri"}
            assert env(container, "PGSSLMODE")["value"] == "verify-full"
            assert "envFrom" not in container
    assert env(job_pod(objects, "gameplane-db-backup")["containers"][0], "KEEP_DAYS")["value"] == "7"
    assert env(job_pod(objects, "gameplane-db-restore")["containers"][0], "BACKUP")["value"] == ""
    # The jobs' labels are the ones the database's network policy lets in.
    rule = one(objects, "NetworkPolicy", "gameplane-db")["spec"]["ingress"][1]
    allowed = rule["from"][0]["podSelector"]["matchExpressions"][0]["values"]
    for name in ("gameplane-db-backup", "gameplane-db-restore"):
        labels = one(objects, "CronJob", name)["spec"]["jobTemplate"]["spec"]["template"]["metadata"]["labels"]
        assert labels["app.kubernetes.io/name"] in allowed, (labels, allowed)
    assert [port["port"] for port in rule["ports"]] == [5432]

    # Settings.
    custom = {"api": {"db": {"bundled": {"backup": {"schedule": "5 1 * * *", "keepDays": 30,
                                                     "storage": {"size": "10Gi", "storageClassName": "slow"}}}}}}
    objects = render(merged(base, BUNDLED, custom), api_versions=CNPG)
    claim = one(objects, "PersistentVolumeClaim", "gameplane-db-backups")
    assert claim["spec"]["storageClassName"] == "slow" and claim["spec"]["resources"]["requests"]["storage"] == "10Gi"
    assert one(objects, "CronJob", "gameplane-db-backup")["spec"]["schedule"] == "5 1 * * *"
    assert env(job_pod(objects, "gameplane-db-backup")["containers"][0], "KEEP_DAYS")["value"] == "30"
    render(merged(BUNDLED, {"api": {"db": {"bundled": {"backup": {"keepDays": 0}}}}}), api_versions=CNPG,
           failure="api.db.bundled.backup.keepDays must be a whole number, 1 or more")

    # Off: no volume and no job, and the database itself is unchanged.
    off = render(merged(base, BUNDLED, {"api": {"db": {"bundled": {"backup": {"enabled": False}}}}}), api_versions=CNPG)
    assert not kinds(off, "CronJob") and not [c for c in kinds(off, "PersistentVolumeClaim") if c["metadata"]["name"] == "gameplane-db-backups"]
    assert one(off, "Cluster", "gameplane-db")
    # SQLite and an own server get none of it.
    for values in ({}, {"api": {"db": {"driver": "postgres", "existingSecret": "own"}}}):
        assert not [c for c in kinds(render(merged(base, values)), "CronJob") if c["metadata"]["name"].startswith("gameplane-db-")]

    # S3: the dump, then restic with the Secret's variables, then the local clean-up.
    s3 = {"api": {"db": {"bundled": {"backup": {"s3": {"existingSecret": "db-s3"}}}}}}
    objects = render(merged(base, BUNDLED, s3), api_versions=CNPG)
    pod = job_pod(objects, "gameplane-db-backup")
    assert [c["name"] for c in pod["initContainers"]] == ["dump", "s3"] and [c["name"] for c in pod["containers"]] == ["prune"]
    restic = pod["initContainers"][1]
    assert restic["image"] == "restic/restic:0.19.1", restic["image"]
    assert restic["envFrom"] == [{"secretRef": {"name": "db-s3"}}]
    # The S3 step never sees the database's password, and the dump never sees the S3 keys.
    assert not [e for e in restic["env"] if e["name"] == "DSN"] and "envFrom" not in pod["initContainers"][0]
    pod = job_pod(objects, "gameplane-db-restore")
    assert [c["name"] for c in pod["initContainers"]] == ["fetch"] and [c["name"] for c in pod["containers"]] == ["restore"]
    render(merged(BUNDLED, s3, {"operator": {"resticImage": ""}}), api_versions=CNPG, failure="needs operator.resticImage")

    for script in ("db-backup.sh", "db-restore.sh"):
        result = subprocess.run(["sh", "-n", str(CHART / "files" / script)], capture_output=True, text=True, check=False)
        assert result.returncode == 0, result.stderr


STUBS = {
    "psql": '''case "$*" in
*"-f "*) for a; do last=$a; done; cp "$last" "$STUB/applied" ;;
*pg_stat_activity*) echo 0 ;;
*to_regclass*) echo t ;;
*"from users"*) echo "$STUB_USERS" ;;
*) echo 1 ;;
esac''',
    "pg_dump": '''while [ "$1" != -f ]; do shift; done
echo dump >"$2"''',
    "pg_restore": '''case "$*" in *--list*) exit 0 ;; esac
while [ "$1" != -f ]; do shift; done
printf '%s\n' 'CREATE SCHEMA public;' 'CREATE TABLE users ();' '-- PostgreSQL database dump complete' >"$2"''',
    "restic": '''echo "$*" >>"$STUB/restic"''',
    "grep": '''[ -z "${STUB_GREP_FAILS:-}" ] || { echo 'CREATE TABLE half'; exit 2; }
exec REALGREP "$@"''',
}


def check_backup_scripts():
    """Runs the two scripts with stand-ins for the database and S3 tools."""
    with tempfile.TemporaryDirectory() as root:
        root = pathlib.Path(root)
        (root / "bin").mkdir()
        for name, body in STUBS.items():
            stub = root / "bin" / name
            stub.write_text("#!/bin/sh\n" + body.replace("REALGREP", shutil.which("grep")) + "\n")
            stub.chmod(0o755)

        def run(script, volume, **env):
            (root / volume / "backups").mkdir(parents=True, exist_ok=True)
            (root / volume / "tmp").mkdir(exist_ok=True)
            # The scripts' two fixed folders become folders of this run.
            text = re.sub(r"(?<![\w/])/(backups|tmp)\b", lambda m: f"{root}/{volume}/{m.group(1)}", (CHART / "files" / script).read_text())
            env = {"PATH": f"{root}/bin:{os.environ['PATH']}", "STUB": f"{root}/{volume}", "DSN": "x", "KEEP_DAYS": "7", "STUB_USERS": "1", **env}
            return subprocess.run(["sh", "-ceu", text], capture_output=True, text=True, check=False, env=env)

        def made(volume, name):
            path = root / volume / name
            return path.read_text() if path.exists() else ""

        # A restore applies the whole backup in one script.
        (root / "a" / "backups").mkdir(parents=True)
        (root / "a" / "backups" / "gameplane-20260101T000000Z.dump").write_text("dump")
        result = run("db-restore.sh", "a", STEP="restore", BACKUP="")
        assert result.returncode == 0, result.stdout + result.stderr
        applied = made("a", "applied").splitlines()
        assert applied == ["drop schema public cascade; create schema public;", "CREATE TABLE users ();", "-- PostgreSQL database dump complete"], applied
        # A step that fails while the script is written leaves the database alone.
        (root / "a" / "applied").unlink()
        result = run("db-restore.sh", "a", STEP="restore", BACKUP="", STUB_GREP_FAILS="1")
        assert result.returncode != 0 and not made("a", "applied"), result.stdout + result.stderr

        # An empty database with older backups on the volume is not a good run,
        # and the S3 step of a job that wrote no file sends nothing.
        result = run("db-backup.sh", "a", STEP="dump", STUB_USERS="0")
        assert result.returncode == 1 and "restore one" in result.stdout, result.stdout + result.stderr
        result = run("db-backup.sh", "a", STEP="s3")
        assert result.returncode == 0 and not made("a", "restic"), result.stdout + result.stderr
        # A new install has nothing to back up yet.
        result = run("db-backup.sh", "b", STEP="dump", STUB_USERS="0")
        assert result.returncode == 0 and not list((root / "b" / "backups").glob("*.dump")), result.stdout + result.stderr
        # The S3 step sends the file that its own job wrote.
        result = run("db-backup.sh", "a", STEP="dump")
        assert result.returncode == 0, result.stdout + result.stderr
        name = made("a", "tmp/dumped").strip()
        assert name and name != "gameplane-20260101T000000Z.dump" and (root / "a" / "backups" / name).exists(), name
        result = run("db-backup.sh", "a", STEP="s3")
        assert result.returncode == 0 and f"backups/{name}" in made("a", "restic"), result.stdout + result.stderr
        # The unfinished file of a job that was killed goes after a day, and
        # the one of a job that may still run stays.
        old, fresh = (root / "a" / "backups" / f"gameplane-2025010{n}T000000Z.dump.part" for n in (1, 2))
        old.write_text("half")
        fresh.write_text("half")
        os.utime(old, (old.stat().st_atime, old.stat().st_mtime - 2 * 86400))
        result = run("db-backup.sh", "a", STEP="prune")
        assert result.returncode == 0 and not old.exists() and fresh.exists(), result.stdout + result.stderr
        assert (root / "a" / "backups" / name).exists(), result.stdout


def main():
    check_other_databases_get_no_cluster()
    check_bundled_database({})
    check_bundled_database(STANDALONE)
    check_copies()
    check_settings()
    check_cloudnativepg_requirement()
    check_postgres_ha()
    check_backups({})
    check_backups(STANDALONE)
    check_backup_scripts()


if __name__ == "__main__":
    main()
