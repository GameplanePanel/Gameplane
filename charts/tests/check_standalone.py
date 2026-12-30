"""CI-only checks for combined, standalone central, and remote deployment roles."""
from pathlib import Path
import subprocess
import tempfile

import yaml

from check_addon_lib import beside, built
from check_gateway import CHART, one, render

# The seven add-ons whose presence records the API mounts (spec 058).
ADDONS = ("dns", "sftp", "mcp-server", "audit-syslog-bridge", "telemetry-receiver", "monitoring", "node-diagnostics")


EXPECTED_CRDS = {
    "gameservers.gameplane.local", "gametemplates.gameplane.local",
    "backups.gameplane.local", "backupschedules.gameplane.local",
    "restores.gameplane.local", "modules.gameplane.local",
    "modulesources.gameplane.local", "clusters.gameplane.local",
    "networkcaptures.gameplane.local", "backupexports.gameplane.local",
    "dnszones.gameplane.local", "dnsrecordsets.gameplane.local",
}


def assert_crds(objects, expected):
    """Require exactly the expected CRD names, with no duplicate definitions."""
    names = [obj["metadata"]["name"] for obj in objects if obj["kind"] == "CustomResourceDefinition"]
    assert set(names) == expected and len(names) == len(expected), names


def hook_crds(objects):
    """Return the CRD names the crd-apply hook ConfigMap carries, rejecting duplicates."""
    data = one(objects, "ConfigMap", "gameplane-crd-manifests")["data"]
    names = [yaml.safe_load(content)["metadata"]["name"] for content in data.values()]
    assert len(names) == len(set(names)), names
    return set(names)


def hook_module_sources(objects):
    """Return the ModuleSources the crd-apply hook applies, by name."""
    data = one(objects, "ConfigMap", "gameplane-module-sources")["data"]["module-sources.yaml"]
    return {obj["metadata"]["name"]: obj for obj in yaml.safe_load_all(data) if obj}


def assert_hook_crds(objects):
    """No native CRDs; the pre-install/pre-upgrade hook carries every CRD."""
    assert_crds(objects, set())
    assert hook_crds(objects) == EXPECTED_CRDS
    job = one(objects, "Job", "gameplane-crd-apply")
    assert job["metadata"]["annotations"]["helm.sh/hook"] == "pre-install,pre-upgrade"


def check_packaged_crds(example):
    """Verify vendored chart archives preserve CRD gating for each install role."""
    # Package only vendored files. Dependency downloads/builds would hide a
    # missing bundled CRD chart and require network access for installation.
    with tempfile.TemporaryDirectory() as directory:
        result = subprocess.run(["helm", "package", str(CHART), "--destination", directory],
                                capture_output=True, text=True, check=False)
        assert result.returncode == 0, result.stderr
        packages = list(Path(directory).glob("gameplane-*.tgz"))
        assert len(packages) == 1, packages
        for upgrade in (False, True):
            for values in ({}, {"api": {"enabled": False}}):
                assert_hook_crds(render(values, chart=packages[0], include_crds=True, upgrade=upgrade))
            for values in ({"operator": {"enabled": False}, "api": {"standalone": True}}, example):
                objects = render(values, chart=packages[0], include_crds=True, upgrade=upgrade)
                assert_crds(objects, set())
                assert not any("crd-apply" in obj["metadata"]["name"] for obj in objects), objects


def check_maintenance_permissions(objects, active):
    name = "gameplane-api-maintenance"
    if not active:
        assert not any(o["metadata"]["name"] == name for o in objects)
        return
    role = one(objects, "Role", name)
    binding = one(objects, "RoleBinding", name)
    assert role["metadata"]["namespace"] == binding["metadata"]["namespace"] == "gameplane-system"
    assert role["rules"] == [{"apiGroups": ["apps"], "resources": ["deployments"],
                              "resourceNames": ["gameplane-api"], "verbs": ["get"]}]
    assert binding["roleRef"] == {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": name}
    assert binding["subjects"] == [{"kind": "ServiceAccount", "name": "gameplane-api", "namespace": "gameplane-system"}]



def check_invitations():
    """Pass a public origin and only the intended Secret keys to the API."""
    origin = "https://panel.example.org:8443/"
    relay = "mail.invites"
    for standalone in (False, True):
        def settings(invites):
            objects = render({"operator": {"enabled": not standalone},
                              "api": {"standalone": standalone, "invitations": invites}})
            env = {}
            for obj in objects:
                for container in obj.get("spec", {}).get("template", {}).get("spec", {}).get("containers", []):
                    for item in container.get("env", []):
                        if item["name"].startswith("GAMEPLANE_INVITE_"):
                            assert container["name"] == "api" and obj["metadata"]["name"] == "gameplane-api"
                            assert item["name"] not in env
                            env[item["name"]] = item
            return env

        assert settings({}) == {}
        config = {"publicURL": origin}
        expected = {"GAMEPLANE_INVITE_PUBLIC_URL": {"name": "GAMEPLANE_INVITE_PUBLIC_URL", "value": origin}}
        assert settings(config) == expected
        for key in ("host", "from", "port", "tls", "username", "password"):
            name = "GAMEPLANE_INVITE_SMTP_" + key.upper()
            ref = {"name": relay, "key": key, "optional": key not in ("host", "from")}
            expected[name] = {"name": name, "valueFrom": {"secretKeyRef": ref}}
        assert settings({**config, "smtpSecretName": relay}) == expected
        assert settings({"publicURL": "https://[2001:db8::1]"})["GAMEPLANE_INVITE_PUBLIC_URL"]["value"] == "https://[2001:db8::1]"

    for invalid in ("http://panel", "https://user@panel", "https://panel/login", "https://panel?",
                    "https://panel#token", "https://panel:0", "https://panel:65536", "https://", True):
        render({"api": {"invitations": {"publicURL": invalid}}}, failure="api.invitations.publicURL")
    render({"api": {"invitations": {"smtpSecretName": relay}}}, failure="requires api.invitations.publicURL")
    render({"api": {"invitations": {**config, "smtpSecretName": "other/secret"}}}, failure="api.invitations.smtpSecretName")
    render({"api": {"invitations": {**config, "password": "ignored"}}}, failure="Store SMTP settings in a Secret")



def check_lost_node_recovery():
    """Retain the original SQLite claim while recovering onto a separate volume."""
    held = render({"api": {"accessMaintenance": True, "accessResetCheckpoint": ""}}, upgrade=True)
    original = one(held, "PersistentVolumeClaim", "gameplane-api-data")
    assert original["metadata"]["annotations"]["helm.sh/resource-policy"] == "keep"
    assert one(held, "Deployment", "gameplane-api")["spec"]["replicas"] == 0

    recovery = "gameplane-api-recovery"
    for maintenance, checkpoint, protocol, replicas in (
        (True, "", "pending", 0),
        (False, "ab" * 32, "1", 1),
    ):
        api = {
            "storage": {"existingClaim": recovery},
            "accessMaintenance": maintenance,
            "accessResetCheckpoint": checkpoint,
        }
        handoff = render({"api": api}, upgrade=True)
        assert not any(
            obj["kind"] == "PersistentVolumeClaim"
            and obj["metadata"]["name"] in ("gameplane-api-data", recovery)
            for obj in handoff
        )
        deployment = one(handoff, "Deployment", "gameplane-api")
        annotations = deployment["metadata"]["annotations"]
        assert annotations["gameplane.local/access-reset-protocol"] == protocol
        assert deployment["spec"]["replicas"] == replicas
        volumes = deployment["spec"]["template"]["spec"]["volumes"]
        data = [v for v in volumes if v["name"] == "data"]
        assert len(data) == 1 and data[0]["persistentVolumeClaim"]["claimName"] == recovery


def check_api_availability():
    """Singleton upgrades and explicit native PostgreSQL HA."""
    check_lost_node_recovery()
    for upgrade in (False, True):
        render({"api": {"accessResetCheckpoint": ""}}, upgrade=upgrade, failure="api.accessResetCheckpoint")
        held = render({"api": {"accessMaintenance": True}}, upgrade=upgrade)
        deployment = one(held, "Deployment", "gameplane-api")
        assert deployment["spec"]["replicas"] == 0
        check_maintenance_permissions(held, True)
        assert deployment["metadata"]["annotations"]["gameplane.local/access-reset-protocol"] == "pending"
        reopened = render({"api": {"accessResetCheckpoint": "f" * 64}}, upgrade=upgrade)
        assert one(reopened, "Deployment", "gameplane-api")["spec"]["replicas"] == 1
        check_maintenance_permissions(reopened, False)
    render({"api": {"accessMaintenance": "false"}}, failure="api.accessMaintenance must be a boolean")
    for digest in ("0" * 63, "0" * 65, "F" * 64, "z" * 64):
        render({"api": {"accessResetCheckpoint": digest}}, failure="api.accessResetCheckpoint")
    render({"api": {"accessResetCheckpoint": False}}, failure="api.accessResetCheckpoint must be a string")
    for standalone in (False, True):
        for driver in ("sqlite", "postgres"):
            values = {"operator": {"enabled": not standalone},
                      "api": {"standalone": standalone, "db": {"driver": driver}}}
            for upgrade in (False, True):
                objects = render(values, upgrade=upgrade)
                deployment = one(objects, "Deployment", "gameplane-api")
                assert deployment["spec"]["replicas"] == 1
                assert deployment["spec"]["strategy"] == {"type": "Recreate", "rollingUpdate": None}
                container = next(c for c in deployment["spec"]["template"]["spec"]["containers"] if c["name"] == "api")
                assert not any(a.startswith("--postgres-ha-protocol") for a in container["args"])
                assert container["livenessProbe"]["httpGet"]["path"] == "/healthz"
                expected_probe = "/readyz/postgres-ha" if driver == "postgres" and not standalone else "/readyz"
                assert container["readinessProbe"]["httpGet"]["path"] == expected_probe
                assert container["readinessProbe"]["failureThreshold"] == 3
                assert container["readinessProbe"]["periodSeconds"] == 5
                assert container["readinessProbe"]["timeoutSeconds"] > 2
                if upgrade and not standalone:
                    role = one(objects, "Role", "gameplane-strategy-migrate")
                    assert role["rules"][0]["resourceNames"] == ["gameplane-api"]
                    job = one(objects, "Job", "gameplane-crd-apply")
                    # Client-side rendering has no live Deployment. Enabling
                    # the API on an older operator-only release must skip the
                    # migration instead of PATCHing an absent resource.
                    assert not any(c["name"] == "migrate-api-strategy" for c in job["spec"]["template"]["spec"].get("initContainers", []))
            held = render({"operator": values["operator"], "api": {**values["api"], "accessMaintenance": True}}, upgrade=True)
            assert one(held, "Deployment", "gameplane-api")["spec"]["replicas"] == 0
            assert one(held, "Deployment", "gameplane-api")["metadata"]["annotations"]["gameplane.local/access-reset-protocol"] == "pending"
            check_maintenance_permissions(held, not standalone)
            for replicas in (0, 2, -1, 1.5):
                values["api"]["replicas"] = replicas
                render(values, failure="api requires api.replicas=1")
    # A remote installation with no API has no singleton requirement.
    render({"api": {"enabled": False, "replicas": 0}})
    check_maintenance_permissions(render({"api": {"enabled": False, "accessMaintenance": True}}), False)
    ha = {"replicas": 2, "postgresHA": {"enabled": True}, "db": {"driver": "postgres", "existingSecret": "panel-dsn"}}
    held = render({"api": {**ha, "accessMaintenance": True}}, upgrade=True)
    assert one(held, "Deployment", "gameplane-api")["spec"]["replicas"] == 0
    for upgrade in (False, True):
        objects = render({"api": ha}, upgrade=upgrade)
        dep = one(objects, "Deployment", "gameplane-api")["spec"]
        assert dep["strategy"] == {"type": "RollingUpdate", "rollingUpdate": {"maxSurge": 0, "maxUnavailable": 1}}
        assert dep["minReadySeconds"] == 5
        pod = dep["template"]["spec"]
        container = next(c for c in pod["containers"] if c["name"] == "api")
        assert container["lifecycle"]["preStop"]["sleep"]["seconds"] == 5
        assert "--postgres-ha-protocol=1" in container["args"]
        term = pod["affinity"]["podAntiAffinity"]["requiredDuringSchedulingIgnoredDuringExecution"][0]
        assert term["topologyKey"] == "kubernetes.io/hostname"
        assert term["labelSelector"]["matchLabels"]["app.kubernetes.io/name"] == "gameplane-api"
        assert one(objects, "PodDisruptionBudget", "gameplane-api")["spec"]["maxUnavailable"] == 1
        assert all("persistentVolumeClaim" not in volume for volume in pod["volumes"])
    # PostgreSQL with no connection of its own is the bundled database, which
    # has a Secret; a connection string passed as a plain value has none.
    for db in ({"driver": "sqlite"}, {"driver": "postgres", "dsn": "postgres://panel@db.example/panel"}):
        render({"api": {**ha, "db": db}}, failure="requires native API mode")
    render({"api": {**ha, "db": {"driver": "postgres"}}}, api_versions=("postgresql.cnpg.io/v1/Cluster",))
    render({"api": {**ha, "standalone": True}, "operator": {"enabled": False}}, failure="requires native API mode")
    for replicas in (0, 1, -1, 1.5):
        render({"api": {**ha, "replicas": replicas}}, failure="at least two integer")


def check_native_permissions():
    restricted = {"operator": {"gameNamespaces": ["tenant-b", "tenant-c"]},
                  "nativeRBAC": {"catalogAdmin": False, "remoteClusters": False, "podAttach": False,
                                 "gameSecretManagement": False, "snapshotContentReclamation": False,
                                 "additionalAPIGameNamespaces": ["tenant-b"], "runtimeSecretNames": ["idp-a"]}}
    objects = render(restricted, upgrade=True)
    roles = {o["metadata"]["name"] for o in objects if o.get("kind") in ("ClusterRole", "ClusterRoleBinding")}
    assert "gameplane-api-read" in roles
    assert not roles.intersection({"gameplane-api-catalog-admin", "gameplane-api-cluster-registration",
                                   "gameplane-operator-snapshot-reclaim"})
    games = [o for o in objects if o.get("kind") == "Role" and o["metadata"]["name"] == "gameplane-api-games"]
    assert {o["metadata"]["namespace"] for o in games} == {"gameplane-games", "tenant-b"}
    namespace_rules = [rule for rule in one(objects, "ClusterRole", "gameplane-api-read")["rules"]
                       if "namespaces" in rule["resources"]]
    assert namespace_rules == [{"apiGroups": [""], "resources": ["namespaces"], "verbs": ["get"],
                                "resourceNames": ["kube-system", "gameplane-games", "tenant-b"]}]
    for role in games:
        service_rules = [rule for rule in role["rules"] if "services" in rule["resources"]]
        assert service_rules == [{"apiGroups": [""], "resources": ["services"], "verbs": ["get"]}]
    assert all("services" not in rule["resources"] for rule in one(objects, "ClusterRole", "gameplane-api-read")["rules"])
    # The API acts only in its allow-list, so the granted namespace must reach it too.
    api = next(c for c in one(objects, "Deployment", "gameplane-api")["spec"]["template"]["spec"]["containers"]
               if c["name"] == "api")
    assert {e["name"]: e.get("value") for e in api["env"]}["GAMEPLANE_EXTRA_NAMESPACES"] == "tenant-b"
    # The operator closes game pods in every managed namespace, so each needs the control-plane rule.
    assert {o["metadata"]["namespace"] for o in objects if o.get("kind") == "NetworkPolicy"
            and o["metadata"]["name"] == "allow-api-to-agent"} == {"gameplane-games", "tenant-b", "tenant-c"}
    assert all(not set(rule["resources"]).intersection({"secrets", "pods/attach"}) for o in games for rule in o["rules"])
    # The API's PTY toggle leaves the operator's graceful-stop capability available.
    operator = [o for o in objects if o.get("kind") == "Role" and o["metadata"]["name"] == "gameplane-operator-manage"]
    assert all(any("pods/attach" in rule["resources"] for rule in o["rules"]) for o in operator)
    credentials = one(objects, "Role", "gameplane-api-credentials")["rules"]
    assert credentials == [
        {"apiGroups": [""], "resources": ["secrets"], "verbs": ["get"], "resourceNames": ["idp-a"]},
        {"apiGroups": [""], "resources": ["configmaps"], "verbs": ["get", "list"]},
    ]
    assert all(o["metadata"]["namespace"] != "gameplane-system-credentials" for o in objects
               if o.get("kind") == "Role" and o["metadata"]["name"] == "gameplane-operator-secrets")
    render({"nativeRBAC": {"additionalAPIGameNamespaces": ["kube-system"]}}, failure="managed game namespaces")
    render({"nativeRBAC": {"remoteClusters": "false"}}, failure="must be a boolean")
    render({"nativeRBAC": {"catalogadmin": False}}, failure="unknown nativeRBAC capability")
    render({"nativeRBAC": {"remoteClusters": False, "runtimeSecretNames": ["*"]}}, failure="explicit Kubernetes Secret names")
    render({"nativeRBAC": {"runtimeSecretNames": ["idp-a"]}}, failure="only restricts credential reads")
    names = ["tenant.backups", "restic-b"]
    limited = render({**restricted, "nativeRBAC": {**restricted["nativeRBAC"], "backupDestinationNames": names}})
    secret_roles = [o for o in limited if o["kind"] == "Role" and o["metadata"]["name"] == "gameplane-api-games"]
    assert {o["metadata"]["namespace"] for o in secret_roles} == {"gameplane-games", "tenant-b"}
    for role in secret_roles:
        secret_rules = [rule for rule in role["rules"] if "secrets" in rule["resources"]]
        assert secret_rules == [{"apiGroups": [""], "resources": ["secrets"], "verbs": ["get"], "resourceNames": names}]
    render({"nativeRBAC": {"backupDestinationNames": names}}, failure="only restricts destination reads")
    for invalid in ("*", "", "Secret", "../escape", "x" * 254, 7):
        render({"nativeRBAC": {"gameSecretManagement": False, "backupDestinationNames": [invalid]}},
               failure="explicit Kubernetes Secret names")
    render({"nativeRBAC": {"gameSecretManagement": False, "backupDestinationNames": "repo"}},
           failure="backupDestinationNames must be a list")


def main():
    """Check deployment roles, standalone key custody, and source/archive CRDs."""
    check_api_availability()
    check_invitations()
    check_native_permissions()
    defaults = render(include_crds=True)
    assert_hook_crds(defaults)
    one(defaults, "Deployment", "gameplane-operator")
    one(defaults, "Deployment", "gameplane-api")
    assert not any(obj["kind"] == "ModuleSource" for obj in defaults)
    default_source = hook_module_sources(defaults)["default"]
    assert default_source["metadata"]["annotations"]["helm.sh/resource-policy"] == "keep"
    # Without the hook the CRDs come from elsewhere first, so the
    # ModuleSource stays an ordinary release object.
    one(render({"crds": {"autoApply": {"enabled": False}}}), "ModuleSource", "default")
    api_rules = one(defaults, "ClusterRole", "gameplane-api-read")["rules"]
    assert all(set(rule["verbs"]) <= {"get", "list", "watch"} for rule in api_rules)
    registration = one(defaults, "ClusterRole", "gameplane-api-cluster-registration")
    assert registration["rules"] == [{"apiGroups": ["gameplane.local"], "resources": ["clusters"],
                                      "verbs": ["create", "update", "delete"]}]
    assert not any("configmaps" in rule.get("resources", []) for rule in api_rules)
    games_role = one(defaults, "Role", "gameplane-api-games")
    assert games_role["metadata"]["namespace"] == "gameplane-games"
    snapshot_rules = [rule for rule in games_role["rules"] if "configmaps" in rule.get("resources", [])]
    assert snapshot_rules == [{"apiGroups": [""], "resources": ["configmaps"], "verbs": ["get"]}]
    assert "--standalone" not in one(defaults, "Deployment", "gameplane-api")["spec"]["template"]["spec"]["containers"][0]["args"]

    # With the operator disabled no chart NetworkPolicies render, so monitors
    # must remain valid without a game-namespace scrape selector.
    values = {
        "operator": {"enabled": False}, "api": {"standalone": True},
        "clusterOps": {"enabled": True},
        "capture": {"enabled": True},
    }
    for upgrade in (False, True):
        objects = render(values, upgrade=upgrade, include_crds=True)
        assert_crds(objects, set())
        # Every part of the monitoring add-on is on by default.
        with built("gameplane-monitoring") as monitoring:
            objects = beside(monitoring, objects, release="gameplane-monitoring")
        # The certificate issuer (spec 057) is the one part with a Kubernetes
        # permission: a Role in the release namespace. The panel still has none.
        issuer = {(kind, "gameplane-pki") for kind in ("NetworkPolicy", "Role", "RoleBinding")}
        assert one(objects, "RoleBinding", "gameplane-pki")["subjects"] == [
            {"kind": "ServiceAccount", "name": "gameplane-pki", "namespace": "gameplane-system"}]
        for obj in objects:
            if (obj["kind"], obj["metadata"]["name"]) in issuer:
                continue
            assert obj["kind"] not in {"ClusterRole", "ClusterRoleBinding", "Role", "RoleBinding", "Namespace", "ModuleSource", "NetworkPolicy", "PodMonitor", "PrometheusRule", "Job"}, obj
            assert "operator" not in obj["metadata"]["name"], obj
            assert not obj["metadata"]["name"].startswith("gameplane-agent"), obj
        one(objects, "Deployment", "gameplane-web")
        one(objects, "ServiceMonitor", "gameplane-api")
        one(objects, "PersistentVolumeClaim", "gameplane-api-data")
        deployment = one(objects, "Deployment", "gameplane-api")
        pod = deployment["spec"]["template"]["spec"]
        assert pod["automountServiceAccountToken"] is False
        assert pod["securityContext"]["fsGroupChangePolicy"] == "OnRootMismatch"
        assert "annotations" not in deployment["spec"]["template"]["metadata"]
        container = pod["containers"][0]
        assert "--standalone" in container["args"]
        assert "--panel-key-file=/keys/panel.key" in container["args"]
        assert not any(arg.startswith("--agent-") for arg in container["args"])
        # The add-on presence records (spec 058) are optional ConfigMap mounts:
        # the panel reads them as files and still holds no Kubernetes token.
        # Its own certificate (spec 057) is a file too.
        assert container["volumeMounts"] == [{"name": "data", "mountPath": "/data"}, {"name": "panel-key", "mountPath": "/keys"},
                                             {"name": "pki", "mountPath": "/etc/gameplane/pki", "readOnly": True}] + [
            {"name": f"addon-{name}", "mountPath": f"/etc/gameplane/addons/{name}", "readOnly": True} for name in ADDONS
        ] + [{"name": "addon-migration", "mountPath": "/etc/gameplane/addon-migration", "readOnly": True},
             {"name": "addon-audit-bridge-token", "mountPath": "/etc/gameplane/addon-secrets/audit-syslog-bridge", "readOnly": True}]
        assert pod["volumes"] == [
            {"name": "data", "persistentVolumeClaim": {"claimName": "gameplane-api-data"}},
            {"name": "panel-key", "persistentVolumeClaim": {"claimName": "gameplane-api-key"}},
            {"name": "pki", "secret": {"secretName": "gameplane-pki-api"}},
        ] + [
            {"name": f"addon-{name}", "configMap": {"name": f"gameplane-addon-{name}", "optional": True}} for name in ADDONS
        ] + [{"name": "addon-migration", "configMap": {"name": "gameplane-addon-migration", "optional": True}},
             {"name": "addon-audit-bridge-token", "secret": {
            "secretName": "gameplane-audit-syslog-bridge-token", "optional": True, "items": [{"key": "token", "path": "token"}]}}]
        one(objects, "PersistentVolumeClaim", "gameplane-api-key")

    # PostgreSQL needs persistent key custody, but no local database volume.
    # Retain Recreate to avoid overlapping API writers, including Secret custody.
    for custody in ({}, {"existingSecret": "protected-panel-key"}):
        objects = render({"operator": {"enabled": False}, "api": {"standalone": True, "db": {"driver": "postgres"}, "panelKey": custody}})
        assert not any(obj["kind"] == "PersistentVolumeClaim" and obj["metadata"]["name"] == "gameplane-api-data" for obj in objects)
        deployment = one(objects, "Deployment", "gameplane-api")
        assert deployment["spec"]["strategy"] == {"type": "Recreate", "rollingUpdate": None}
        pod = deployment["spec"]["template"]["spec"]
        assert not any(volume["name"] == "data" for volume in pod["volumes"])
        assert not any(mount["name"] == "data" for mount in pod["containers"][0]["volumeMounts"])
        assert any(mount["name"] == "panel-key" and mount["mountPath"] == "/keys" for mount in pod["containers"][0]["volumeMounts"])
        if not custody:
            one(objects, "PersistentVolumeClaim", "gameplane-api-key")
    objects = render({"operator": {"enabled": False}, "api": {"standalone": True, "storage": {"existingClaim": "panel-data"}, "panelKey": {"storage": {"existingClaim": "panel-key"}}}})
    assert not any(obj["kind"] == "PersistentVolumeClaim" for obj in objects)
    assert one(objects, "Deployment", "gameplane-api")["spec"]["template"]["spec"]["volumes"][0]["persistentVolumeClaim"]["claimName"] == "panel-data"

    # Externally provisioned keys are mounted read-only, without generating a key PVC.
    objects = render({"operator": {"enabled": False}, "api": {"standalone": True, "panelKey": {"existingSecret": "protected-panel-key", "secretKey": "master"}}})
    pod = one(objects, "Deployment", "gameplane-api")["spec"]["template"]["spec"]
    assert "--panel-key-provisioned" in pod["containers"][0]["args"]
    assert {"name": "panel-key", "mountPath": "/keys", "readOnly": True} in pod["containers"][0]["volumeMounts"]
    key_volume = next(volume for volume in pod["volumes"] if volume["name"] == "panel-key")
    assert key_volume["secret"] == {"secretName": "protected-panel-key", "defaultMode": 0o440, "items": [{"key": "master", "path": "panel.key"}]}
    assert not any(obj["kind"] == "PersistentVolumeClaim" and obj["metadata"]["name"] == "gameplane-api-key" for obj in objects)

    for custody in ({}, {"existingSecret": "protected-panel-key", "secretKey": "next"}):
        objects = render({"operator": {"enabled": False}, "api": {"standalone": True, "panelKey": {**custody, "fileName": "panel-next.key"}}})
        pod = one(objects, "Deployment", "gameplane-api")["spec"]["template"]["spec"]
        assert "--panel-key-file=/keys/panel-next.key" in pod["containers"][0]["args"]
        if custody:
            volume = next(volume for volume in pod["volumes"] if volume["name"] == "panel-key")
            assert volume["secret"]["items"] == [{"key": "next", "path": "panel-next.key"}]
    render({"operator": {"enabled": False}, "api": {"standalone": True, "panelKey": {"fileName": "../outside.key"}}}, failure="api.panelKey.fileName must be a simple filename")

    render({"operator": {"enabled": False}, "api": {"standalone": True, "panelKey": {"existingSecret": "key", "storage": {"existingClaim": "key-pvc"}}}}, failure="choose either api.panelKey.existingSecret or api.panelKey.storage.existingClaim")

    objects = render({"operator": {"enabled": False}, "api": {"standalone": True, "remoteAllowedCIDRs": ["10.20.0.0/16", "fd12:3456::/48"]}})
    args = one(objects, "Deployment", "gameplane-api")["spec"]["template"]["spec"]["containers"][0]["args"]
    assert "--remote-allowed-cidrs=10.20.0.0/16,fd12:3456::/48" in args

    remote = render({"api": {"enabled": False}}, include_crds=True)
    assert_hook_crds(remote)
    one(remote, "Deployment", "gameplane-operator")
    # The operator makes the CA at run time, so the render holds none (spec 057).
    assert not any(obj["kind"] == "Secret" and obj["metadata"]["name"].startswith("gameplane-agent-") for obj in remote)
    assert not any(obj["metadata"]["name"] in {"gameplane-api", "gameplane-web"} for obj in remote)
    disabled = render({"operator": {"enabled": False}}, include_crds=True)
    assert_crds(disabled, set())
    one(disabled, "Job", "gameplane-crd-apply")
    assert not any("operator" in obj["metadata"]["name"] for obj in disabled)
    one(disabled, "Deployment", "gameplane-api")

    render({"api": {"standalone": True}}, failure="api.standalone requires operator.enabled=false")
    render({"operator": {"enabled": False}, "api": {"enabled": False, "standalone": True}}, failure="api.standalone requires api.enabled=true")
    render({"operator": {"enabled": False}, "api": {"standalone": True, "replicas": 2}}, failure="api requires api.replicas=1")
    example = yaml.safe_load((Path(__file__).parents[1] / "gameplane/examples/standalone-panel-values.yaml").read_text())
    example["api"]["db"] = {"driver": "sqlite"}  # the example leaves the choice open
    for upgrade in (False, True):
        objects = render(example, include_crds=True, upgrade=upgrade)
        assert_crds(objects, set())
        one(objects, "Deployment", "gameplane-api")
        assert not any("crd-apply" in obj["metadata"]["name"] for obj in objects), objects
        assert_hook_crds(render(include_crds=True, upgrade=upgrade))
        assert_hook_crds(render({"api": {"enabled": False}}, include_crds=True, upgrade=upgrade))
    check_packaged_crds(example)


if __name__ == "__main__":
    main()
