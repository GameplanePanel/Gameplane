"""CI-only checks for the panel database choice and the bundled PostgreSQL (spec 055)."""
import os
import pathlib
import re
import shutil
import subprocess
import tempfile
import time

import yaml

from check_addon_lib import beside, built
from check_gateway import CHART, one, render

CNPG = ("postgresql.cnpg.io/v1", "postgresql.cnpg.io/v1/DatabaseRole")
ADMISSION = tuple(f"admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy{kind}" for kind in ("", "Binding"))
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


def check_offline_render_needs_a_choice():
    """A render that cannot see the cluster stops until api.db.driver is set (OD-7)."""
    unset = {"api": {"db": {"driver": ""}}}
    argo = {"argoCD": {"enabled": True}, "crds": {"autoApply": {"enabled": False}}}
    for base in ({}, STANDALONE, argo):
        for upgrade in (False, True):
            render(merged(base, unset), upgrade=upgrade, api_versions=CNPG + ADMISSION, failure="Set api.db.driver to sqlite")
    # A gateway install has no panel database, so it needs no choice.
    render({"api": {"enabled": False}})

    # A connection without a kind stops too, and the message never repeats it.
    secret = "do-not-print-this"
    for connection in ({"existingSecret": "own-db"}, {"dsn": f"postgres://panel:{secret}@db.example/panel"}):
        with tempfile.TemporaryDirectory() as directory:
            values = pathlib.Path(directory) / "values.yaml"
            values.write_text(yaml.safe_dump({"api": {"accessResetCheckpoint": "fresh", "db": {"driver": "", **connection}}}), encoding="utf-8")
            result = subprocess.run(["helm", "template", "gameplane", str(CHART), "--set-string", "image.tag=dev", "--values", str(values)],
                                    capture_output=True, text=True, check=False)
        assert result.returncode != 0 and "Set api.db.driver to postgres" in result.stderr, result.stderr
        assert secret not in result.stdout + result.stderr, "the refusal prints the connection string"


def check_example_values():
    """The example values name no database, so an install on SQLite that takes one never lands on an empty database."""
    for name in ("argocd", "standalone-panel", "hardened-hosting"):
        values = yaml.safe_load((CHART / "examples" / f"{name}-values.yaml").read_text(encoding="utf-8"))
        assert values["api"]["db"] == {"driver": ""}, name
        render(values, api_versions=CNPG + ADMISSION, failure="Set api.db.driver to sqlite")
        assert one(render(merged(values, BUNDLED), api_versions=CNPG + ADMISSION), "Cluster", "gameplane-db")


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

    with built("gameplane-monitoring") as monitoring:
        check_database_monitoring(base, monitoring)


def check_database_monitoring(base, chart):
    """The monitoring add-on (spec 058) opens and reads the metrics port of the copies."""
    def render_monitored(monitoring, values=None):
        main = render(merged(base, BUNDLED, values or {}), api_versions=CNPG)
        return beside(chart, main, monitoring, release="gameplane-monitoring")

    scrape = {"matchLabels": {"kubernetes.io/metadata.name": "monitoring"}}
    monitored = render_monitored({"serviceMonitors": {"enabled": True, "scrapeNamespaceSelector": scrape}})
    # NetworkPolicies on the same Pods add up: the add-on's rule sits beside the database's own.
    opened = one(monitored, "NetworkPolicy", "allow-prometheus-to-database")["spec"]
    assert opened["podSelector"] == one(monitored, "NetworkPolicy", "gameplane-db")["spec"]["podSelector"], opened
    assert opened["policyTypes"] == ["Ingress"], opened
    assert opened["ingress"] == [{"from": [{"namespaceSelector": scrape}], "ports": [{"protocol": "TCP", "port": 9187}]}], opened
    assert database_ports(monitored) == {5432, 8000, 9187}, database_ports(monitored)
    assert one(monitored, "PodMonitor", "gameplane-db")
    # With monitors on and no namespace named, the metrics port stays closed,
    # and nothing that needs those metrics is rendered.
    unnamed = render_monitored({"serviceMonitors": {"enabled": True}, "rules": {"enabled": True}},
                               {"networkPolicies": {"enabled": False}})
    assert database_ports(unnamed) == {5432, 8000}, database_ports(unnamed)
    assert not [d for d in unnamed if d["kind"] == "PodMonitor" and d["metadata"]["name"] == "gameplane-db"]
    alerts = [rule["alert"] for group in one(unnamed, "PrometheusRule", "gameplane-database")["spec"]["groups"] for rule in group["rules"]]
    assert alerts and "GameplaneDatabaseCopiesMissing" not in alerts, alerts
    # Scrape policies the administrator brings open nothing here, and keep the alerts.
    external = render_monitored({"serviceMonitors": {"enabled": True, "externallyManagedPolicy": True}, "rules": {"enabled": True}})
    assert database_ports(external) == {5432, 8000}, database_ports(external)
    assert one(external, "PodMonitor", "gameplane-db")


def database_ports(objects):
    """Return the ports every policy on the database Pods opens together."""
    policies = [p["spec"] for p in kinds(objects, "NetworkPolicy")
                if p["spec"]["podSelector"] == {"matchLabels": {"cnpg.io/cluster": "gameplane-db"}}]
    return {port["port"] for policy in policies for rule in policy["ingress"] for port in rule["ports"]}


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

    # S3: the clean-up of the volume and the dump first, so that neither waits for S3, then restic with the Secret's variables.
    s3 = {"api": {"db": {"bundled": {"backup": {"s3": {"existingSecret": "db-s3"}}}}}}
    objects = render(merged(base, BUNDLED, s3), api_versions=CNPG)
    pod = job_pod(objects, "gameplane-db-backup")
    assert [c["name"] for c in pod["initContainers"]] == ["all"] and [c["name"] for c in pod["containers"]] == ["s3"]
    restic = pod["containers"][0]
    # A second try of one job finds the backup of the first by the job's own id.
    for container in pod["initContainers"] + pod["containers"]:
        assert env(container, "JOB")["valueFrom"]["fieldRef"]["fieldPath"] == "metadata.labels['batch.kubernetes.io/controller-uid']"
    assert restic["image"] == "restic/restic:0.20.0", restic["image"]
    assert restic["envFrom"] == [{"secretRef": {"name": "db-s3"}}]
    # k3s refuses a new Pod for a moment before its network policy applies: the job must wait, not fail.
    assert env(pod["initContainers"][0], "WAIT")["value"] == "300"
    # Only the first backup of a release, which an offline render has not, may succeed next to earlier backups on S3.
    assert [e for c in pod["initContainers"] + pod["containers"] for e in c["env"] if e["name"] == "FIRST"] == [
        {"name": "FIRST", "value": "false"}
    ]
    assert env(restic, "FIRST")["value"] == "false"
    # The S3 step never sees the database's password, and the dump never sees the S3 keys.
    assert not [e for e in restic["env"] if e["name"] == "DSN"] and "envFrom" not in pod["initContainers"][0]
    pod = job_pod(objects, "gameplane-db-restore")
    assert [c["name"] for c in pod["initContainers"]] == ["fetch"] and [c["name"] for c in pod["containers"]] == ["restore"]
    render(merged(BUNDLED, s3, {"operator": {"resticImage": ""}}), api_versions=CNPG, failure="needs operator.resticImage")

    # Every step runs the lock first and then its script, as one text.
    for name, script in (("gameplane-db-backup", "db-backup.sh"), ("gameplane-db-restore", "db-restore.sh")):
        pod = job_pod(objects, name)
        for container in pod["initContainers"] + pod["containers"]:
            assert container["args"] == [script_text(script)], container["name"]
        result = subprocess.run(["sh", "-n"], input=script_text(script), capture_output=True, text=True, check=False)
        assert result.returncode == 0, result.stderr


def check_recovery_claim():
    """A replacement claim can bind without backing up an empty database over S3."""
    s3 = {"api": {"db": {"bundled": {"backup": {"s3": {"existingSecret": "db-s3"}}}}}}
    restore = merged(BUNDLED, s3, {"api": {"accessMaintenance": True}})

    def initial_jobs(objects):
        return [job for job in kinds(objects, "Job") if job["metadata"]["name"].startswith("gameplane-db-")]

    assert not initial_jobs(render(restore, api_versions=CNPG))
    with tempfile.TemporaryDirectory() as directory:
        chart = pathlib.Path(directory) / "chart"
        shutil.copytree(CHART, chart)
        template = chart / "templates/database-backup.yaml"
        # Supply only Helm's live lookup results. The real recovery drill uses a new PVC.
        live = 'include "gameplane.liveCluster" .'
        lookup = 'lookup "v1" "PersistentVolumeClaim" .Release.Namespace "gameplane-db-backups"'
        source = template.read_text()
        assert live in source and lookup in source

        def live_render(values, claim):
            template.write_text(source.replace(live, '"true"').replace(lookup, claim))
            return render(values, upgrade=True, chart=chart, api_versions=CNPG)

        ordinary = live_render(merged(BUNDLED, s3), "dict")
        first = one(ordinary, "Job", "gameplane-db-first-backup")["spec"]["template"]["spec"]
        assert [c["name"] for c in first["initContainers"] + first["containers"]] == ["all", "s3"]
        assert env(first["initContainers"][0], "WAIT")["value"] == "300"
        # Only the release's initial Job can acknowledge earlier S3 backups.
        assert env(first["containers"][0], "FIRST")["value"] == "true"
        for cron in ("gameplane-db-backup", "gameplane-db-restore"):
            scheduled = job_pod(ordinary, cron)
            for task in scheduled["initContainers"] + scheduled["containers"]:
                if task["name"] == "s3":
                    assert env(task, "FIRST")["value"] == "false", (cron, task["name"])
                else:
                    assert env(task, "FIRST") is None, (cron, task["name"])

        for base, response in (({}, "dict"), (STANDALONE, 'dict "status" (dict "phase" "Pending")')):
            objects = live_render(merged(base, restore), response)
            jobs = initial_jobs(objects)
            job = one(jobs, "Job", "gameplane-db-bind-backups")
            assert len(jobs) == 1
            assert job["spec"]["template"]["metadata"]["labels"]["app.kubernetes.io/name"] == "gameplane-db-bind-backups"
            pod = job["spec"]["template"]["spec"]
            assert pod["automountServiceAccountToken"] is False and "initContainers" not in pod
            assert pod["securityContext"] == first["securityContext"]
            assert pod["volumes"] == [{"name": "backups", "persistentVolumeClaim": {"claimName": "gameplane-db-backups"}}]
            container, = pod["containers"]
            assert container["securityContext"] == first["initContainers"][0]["securityContext"]
            assert "env" not in container and "envFrom" not in container
            assert container["volumeMounts"] == [{"name": "backups", "mountPath": "/backups"}]
            assert container["args"] == ["test -d /backups && test -x /backups && test -w /backups"]
            assert one(objects, "CronJob", "gameplane-db-restore")["spec"]["suspend"] is True
            assert job_pod(objects, "gameplane-db-backup")["containers"][0]["args"] == [script_text("db-backup.sh")]

        for phase in ("Bound", "Lost"):
            assert not initial_jobs(live_render(restore, f'dict "status" (dict "phase" "{phase}")'))


def script_text(script):
    """A job's script as the chart passes it: the lock of the backup volume, then the script."""
    return (CHART / "files" / "db-lock.sh").read_text() + "\n" + (CHART / "files" / script).read_text()


STUBS = {
    "psql": """case "$*" in
*"-f "*) for a; do last=$a; done; cp "$last" "$STUB/applied" ;;
*pg_stat_activity*) echo 0 ;;
*to_regclass*) echo t ;;
*"from users"*) echo "$STUB_USERS" ;;
*) echo 1 ;;
esac""",
    # STUB_DUMP: fails (no room), steal (another job takes the lock meanwhile), slow (to be stopped).
    "pg_dump": """while [ "$1" != -f ]; do shift; done
echo dump >"$2"
case "${STUB_DUMP:-}" in
fails) echo "pg_dump: error: could not write to output file: No space left on device" >&2; exit 1 ;;
steal) echo other >"$(dirname "$2")/.lock/owner" ;;
slow) exec sleep 60 ;;
esac""",
    # A file that is cut short has a good list of contents and cannot be read to its end.
    "pg_restore": """case "$*" in *--list*) exit 0 ;; esac
while [ "$1" != -f ]; do shift; done
[ -z "${STUB_CUT:-}" ] || { echo "pg_restore: error: could not read from input file: end of file" >&2; exit 1; }
for a; do last=$a; done
[ "$(cat "$last" 2>/dev/null)" != cut ] || { echo "pg_restore: error: could not read from input file: end of file" >&2; exit 1; }
[ "$2" = /dev/null ] || printf '%s\n' 'CREATE SCHEMA public;' 'CREATE TABLE users ();' '-- PostgreSQL database dump complete' >"$2\"""",
    # STUB_S3: away (every command fails), holds (earlier snapshots exist).
    "restic": """echo "$*" >>"$STUB/restic"
[ "${STUB_S3:-}" != away ] || exit 1
case "$1" in snapshots) [ "${STUB_S3:-}" != holds ] && echo '[]' || echo '[{"id":"abc"}]' ;; esac""",
    "grep": """[ -z "${STUB_GREP_FAILS:-}" ] || { echo 'CREATE TABLE half'; exit 2; }
exec REALGREP "$@\"""",
}
OLD = "gameplane-20260101T000000Z.dump"


def check_backup_scripts():
    """Runs the two scripts with stand-ins for the database and S3 tools."""
    with tempfile.TemporaryDirectory() as root:
        root = pathlib.Path(root)
        (root / "bin").mkdir()
        for name, body in STUBS.items():
            stub = root / "bin" / name
            stub.write_text("#!/bin/sh\n" + body.replace("REALGREP", shutil.which("grep")) + "\n")
            stub.chmod(0o755)

        def command(script, volume, **env):
            (root / volume / "backups").mkdir(parents=True, exist_ok=True)
            (root / volume / "tmp").mkdir(exist_ok=True)
            # The scripts' two fixed folders become folders of this run.
            text = re.sub(r"(?<![\w/])/(backups|tmp)\b", lambda m: f"{root}/{volume}/{m.group(1)}", script_text(script))
            env = {"PATH": f"{root}/bin:{os.environ['PATH']}", "STUB": f"{root}/{volume}", "DSN": "x", "KEEP_DAYS": "7",
                   "STUB_USERS": "1", "LOCK_WAIT": "0", "HOSTNAME": "job", **env}
            return ["sh", "-ceu", text], env

        def run(script, volume, **env):
            args, env = command(script, volume, **env)
            return subprocess.run(args, capture_output=True, text=True, check=False, env=env)

        def made(volume, name):
            path = root / volume / name
            return path.read_text() if path.exists() else ""

        def files(volume, pattern="*"):
            return sorted(path.name for path in (root / volume / "backups").glob(pattern))

        def aged(volume, name, days=0, hours=0, text="dump"):
            path = root / volume / "backups" / name
            path.mkdir() if name == ".lock" else path.write_text(text)
            then = time.time() - days * 86400 - hours * 3600
            os.utime(path, (then, then))

        def free(volume):
            """No lock and no unfinished file stay behind."""
            return not files(volume, ".lock*") and not files(volume, "*.part")

        # A restore applies the whole backup in one script, and first saves what the database holds.
        (root / "a" / "backups").mkdir(parents=True)
        (root / "a" / "backups" / OLD).write_text("dump")
        result = run("db-restore.sh", "a", STEP="restore", BACKUP="")
        assert result.returncode == 0, result.stdout + result.stderr
        applied = made("a", "applied").splitlines()
        assert applied == ["drop schema public cascade; create schema public;", "CREATE TABLE users ();", "-- PostgreSQL database dump complete"], applied
        assert len(files("a", "before-restore-*.dump")) == 1 and free("a"), files("a")
        # A step that fails while the script is written leaves the database alone.
        (root / "a" / "applied").unlink()
        result = run("db-restore.sh", "a", STEP="restore", BACKUP="", STUB_GREP_FAILS="1")
        assert result.returncode != 0 and not made("a", "applied") and free("a"), result.stdout + result.stderr
        # So does a backup file that cannot be read to its end, and a volume without room for the copy from before.
        result = run("db-restore.sh", "a", STEP="restore", BACKUP="", STUB_CUT="1")
        assert result.returncode != 0 and not made("a", "applied") and free("a"), result.stdout + result.stderr
        result = run("db-restore.sh", "a", STEP="restore", BACKUP="", STUB_DUMP="fails")
        assert result.returncode != 0 and "no room to save" in result.stdout and not made("a", "applied"), result.stdout + result.stderr
        assert len(files("a", "before-restore-*.dump")) == 1 and free("a"), files("a")

        # An empty database with older backups on the volume is not a good run,
        # and the S3 step of a job that wrote no file sends nothing.
        result = run("db-backup.sh", "a", STEP="all", STUB_USERS="0")
        assert result.returncode == 1 and "restore one" in result.stdout and free("a"), result.stdout + result.stderr
        result = run("db-backup.sh", "a", STEP="s3")
        assert result.returncode == 0 and " backup " not in made("a", "restic") and free("a"), result.stdout + result.stderr
        # A new install has nothing to back up yet: on the volume, and on S3.
        result = run("db-backup.sh", "b", STEP="all", STUB_USERS="0")
        assert result.returncode == 0 and not files("b", "*.dump") and free("b"), result.stdout + result.stderr
        result = run("db-backup.sh", "b", STEP="s3")
        assert result.returncode == 0 and "nothing to send" in result.stdout, result.stdout + result.stderr
        # A lost cluster with an empty new volume, and backups on S3: not a good run, or the backups would grow old unseen.
        for overrides in ({}, {"FIRST": "false"}):
            result = run("db-backup.sh", "b", STEP="s3", STUB_S3="holds", **overrides)
            assert result.returncode == 1 and "S3 holds backups" in result.stdout and free("b"), result.stdout + result.stderr
        # The job that the release starts itself says the same but succeeds: its failure would fail `helm upgrade --wait` during a recovery.
        result = run("db-backup.sh", "b", STEP="s3", STUB_S3="holds", FIRST="true")
        assert result.returncode == 0 and "S3 holds backups" in result.stdout and free("b"), result.stdout + result.stderr
        # S3 that cannot be asked is not "nothing there".
        result = run("db-backup.sh", "b", STEP="s3", STUB_S3="away")
        assert result.returncode == 1 and "could not be asked" in result.stdout and free("b"), result.stdout + result.stderr
        result = run("db-backup.sh", "b", STEP="s3", STUB_S3="away", FIRST="true")
        assert result.returncode == 1 and "could not be asked" in result.stdout and free("b"), result.stdout + result.stderr

        # The S3 step sends the file that its own job wrote.
        result = run("db-backup.sh", "a", STEP="all", JOB="one")
        assert result.returncode == 0 and free("a"), result.stdout + result.stderr
        name = made("a", "tmp/dumped").strip()
        assert name and name != OLD and name in files("a"), name
        result = run("db-backup.sh", "a", STEP="s3")
        assert result.returncode == 0 and f"backups/{name}" in made("a", "restic") and free("a"), result.stdout + result.stderr
        # While S3 is away the job fails, and each new try sends the same file: the volume does not fill.
        result = run("db-backup.sh", "a", STEP="s3", STUB_S3="away")
        assert result.returncode != 0 and name in files("a") and free("a"), result.stdout + result.stderr
        (root / "a" / "tmp" / "dumped").unlink()
        time.sleep(1.1)
        before = files("a", "gameplane-*.dump")
        result = run("db-backup.sh", "a", STEP="all", JOB="one")
        assert result.returncode == 0 and "earlier try" in result.stdout, result.stdout + result.stderr
        assert files("a", "gameplane-*.dump") == before and made("a", "tmp/dumped").strip() == name, files("a")
        # A file that was damaged since the first try is read again, not trusted: it is removed, and the
        # job writes and names a new backup. S3 never gets the damaged one.
        (root / "a" / "backups" / name).write_text("cut")
        (root / "a" / "tmp" / "dumped").unlink()
        time.sleep(1.1)
        result = run("db-backup.sh", "a", STEP="all", JOB="one")
        assert result.returncode == 0 and "can no longer be read" in result.stdout, result.stdout + result.stderr
        again = made("a", "tmp/dumped").strip()
        assert again and again != name and name not in files("a") and made("a", f"backups/{again}") == "dump\n", (again, files("a"))
        assert made("a", "backups/.job-one").strip() == again and free("a"), files("a", ".job-*")
        result = run("db-backup.sh", "a", STEP="s3")
        assert result.returncode == 0 and made("a", "restic").count(f"backups/{again}") == 1, made("a", "restic")
        before = files("a", "gameplane-*.dump")
        time.sleep(1.1)
        # Another night is another job, with a backup of its own.
        result = run("db-backup.sh", "a", STEP="all", JOB="two")
        assert result.returncode == 0 and len(files("a", "gameplane-*.dump")) == len(before) + 1, files("a")

        # A backup that cannot be read to its end is not kept, not named for S3, and nothing is deleted for it.
        (root / "c" / "backups").mkdir(parents=True)
        aged("c", OLD, days=30)
        result = run("db-backup.sh", "c", STEP="all", JOB="three", STUB_CUT="1")
        assert result.returncode != 0 and files("c") == [OLD] and not made("c", "tmp/dumped"), (result.stdout + result.stderr, files("c"))
        result = run("db-backup.sh", "c", STEP="s3")
        assert " backup " not in made("c", "restic"), made("c", "restic")
        # A volume without room: a clear message, the good backup stays.
        result = run("db-backup.sh", "c", STEP="all", STUB_DUMP="fails")
        assert result.returncode != 0 and "If the volume is full" in result.stdout and files("c") == [OLD], (result.stdout + result.stderr, files("c"))

        # Clean-up: files past the days to keep go, also those of a restore and those left by a
        # killed job, before the new backup is written and whatever S3 does later.
        aged("c", "gameplane-20260102T000000Z.dump", days=8)
        aged("c", "gameplane-20260103T000000Z.dump", days=6)
        aged("c", "before-restore-20260101T000000Z.dump", days=8)
        aged("c", "before-restore-20260104T000000Z.dump", days=1)
        aged("c", "gameplane-20260105T000000Z.dump.part", days=2)
        aged("c", "gameplane-20260106T000000Z.dump.part", hours=1)
        aged("c", ".job-old", days=2)
        result = run("db-backup.sh", "c", STEP="all", JOB="four")
        assert result.returncode == 0, result.stdout + result.stderr
        kept = files("c")
        new = made("c", "tmp/dumped").strip()
        assert kept == sorted(["gameplane-20260103T000000Z.dump", "before-restore-20260104T000000Z.dump",
                               "gameplane-20260106T000000Z.dump.part", new, ".job-four"]), kept
        result = run("db-backup.sh", "c", STEP="s3", STUB_S3="away")
        assert result.returncode != 0 and new in files("c"), result.stdout + result.stderr
        # The newest backup stays whatever its age: here the database is empty, so the run fails and deletes nothing.
        (root / "d" / "backups").mkdir(parents=True)
        aged("d", OLD, days=30)
        result = run("db-backup.sh", "d", STEP="all", STUB_USERS="0")
        assert result.returncode == 1 and files("d") == [OLD], files("d")

        # One lock for backup, S3 step and restore: none starts while another job holds it, and none removes it.
        (root / "e" / "backups").mkdir(parents=True)
        aged("e", OLD)
        aged("e", ".lock")
        (root / "e" / "backups" / ".lock" / "owner").write_text("other\n")
        (root / "e" / "tmp").mkdir()
        (root / "e" / "tmp" / "dumped").write_text(OLD + "\n")
        for script, step in (("db-backup.sh", "all"), ("db-backup.sh", "s3"), ("db-restore.sh", "restore")):
            result = run(script, "e", STEP=step, BACKUP="")
            assert result.returncode == 1 and "still holds the backup volume" in result.stdout and "other" in result.stdout, (step, result.stdout + result.stderr)
            assert made("e", "backups/.lock/owner") == "other\n" and files("e", "*.dump") == [OLD] and not made("e", "applied") and not made("e", "restic"), step
        # The step that only fetches from S3 touches neither the volume nor the database, and needs no lock.
        result = run("db-restore.sh", "e", STEP="fetch", BACKUP="s3:latest")
        assert result.returncode == 0 and "restore latest" in made("e", "restic"), result.stdout + result.stderr
        (root / "e" / "restic").unlink()
        # A lock of a job that was killed is taken over after two hours, not before.
        os.utime(root / "e" / "backups" / ".lock", (time.time() - 3600,) * 2)
        result = run("db-restore.sh", "e", STEP="restore", BACKUP="")
        assert result.returncode == 1 and not made("e", "applied"), result.stdout + result.stderr
        os.utime(root / "e" / "backups" / ".lock", (time.time() - 3 * 3600,) * 2)
        result = run("db-restore.sh", "e", STEP="restore", BACKUP="")
        assert result.returncode == 0 and made("e", "applied") and free("e"), result.stdout + result.stderr
        # A job whose lock was taken over meanwhile leaves the lock of the other job alone.
        result = run("db-backup.sh", "e", STEP="all", STUB_DUMP="steal")
        assert result.returncode == 0 and made("e", "backups/.lock/owner") == "other\n", result.stdout + result.stderr
        shutil.rmtree(root / "e" / "backups" / ".lock")
        (root / "e" / "applied").unlink()

        # A job that is stopped ends at once, stops its command and frees the lock.
        for script, step in (("db-backup.sh", "all"), ("db-restore.sh", "restore")):
            args, env = command(script, "e", STEP=step, BACKUP=OLD, STUB_DUMP="slow")
            with subprocess.Popen(args, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as job:
                end = time.time() + 10
                while not files("e", "*.part") and time.time() < end:
                    time.sleep(0.1)
                assert files("e", "*.part") and files("e", ".lock"), files("e")
                job.terminate()
                assert job.wait(timeout=10) == 143, job.returncode
            assert free("e") and not made("e", "applied"), (step, files("e"))


def main():
    check_other_databases_get_no_cluster()
    check_offline_render_needs_a_choice()
    check_example_values()
    check_bundled_database({})
    check_bundled_database(STANDALONE)
    check_copies()
    check_settings()
    check_cloudnativepg_requirement()
    check_postgres_ha()
    check_backups({})
    check_backups(STANDALONE)
    check_recovery_claim()
    check_backup_scripts()


if __name__ == "__main__":
    main()
