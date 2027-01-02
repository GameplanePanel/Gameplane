"""CI contract for Argo CD's offline native Helm profile."""
import subprocess

import yaml

from check_gateway import CHART, one


PROFILE = CHART / "examples" / "argocd-values.yaml"
ADMISSION = "admissionregistration.k8s.io/v1/"
POLICY = ADMISSION + "ValidatingAdmissionPolicy"
BINDING = ADMISSION + "ValidatingAdmissionPolicyBinding"


def render(*flags, capabilities=(POLICY, BINDING), failure=None, checkpoint=None):
    cmd = ["helm", "template", "gameplane", str(CHART), "--namespace", "gameplane-system",
           "--kube-version", "1.34.0", "--set-string", "image.tag=dev", "--values", str(PROFILE),
           "--set", "api.db.driver=sqlite"]
    for capability in capabilities:
        cmd.extend(["--api-versions", capability])
    if checkpoint is not None:
        cmd.extend(["--set-string", f"api.accessResetCheckpoint={checkpoint}"])
    result = subprocess.run(cmd + list(flags), capture_output=True, check=False)
    if failure:
        assert result.returncode and failure.encode() in result.stderr, result.stderr.decode()
    else:
        result.check_returncode()
    return result.stdout


def objects(output):
    return [obj for obj in yaml.safe_load_all(output) if obj]


def check_trust(resources, ca, client):
    checksums = []
    for name in ("gameplane-api", "gameplane-operator"):
        template = one(resources, "Deployment", name)["spec"]["template"]
        volumes = {v["name"]: v for v in template["spec"]["volumes"]}
        assert volumes["agent-ca"]["secret"]["secretName"] == ca
        assert volumes["agent-client"]["secret"]["secretName"] == client
        checksums.append(template["metadata"]["annotations"]["checksum/mtls"])
    assert checksums[0] == checksums[1]
    return checksums[0]


def main():
    for flags in ((), ("--is-upgrade",)):
        render(*flags, checkpoint="", failure="api.accessResetCheckpoint")
        render(*flags, checkpoint="invalid", failure="api.accessResetCheckpoint")
    held = objects(render("--set", "api.accessMaintenance=true", checkpoint=""))
    deployment = one(held, "Deployment", "gameplane-api")
    assert deployment["spec"]["replicas"] == 0
    assert deployment["metadata"]["annotations"]["gameplane.local/access-reset-protocol"] == "pending"
    render("--set", "api.accessMaintenance=true", failure="Clear api.accessResetCheckpoint")
    render("--set", "api.enabled=false", checkpoint="")
    # Render the example as shipped. Injecting a checkpoint here can hide a
    # broken fresh-install profile.
    assert yaml.safe_load(PROFILE.read_text(encoding="utf-8"))["api"]["accessResetCheckpoint"] == "fresh"
    output = render()
    assert output == render() == render("--is-upgrade"), "render depends on time, randomness or release state"
    resources = objects(output)
    for obj in resources:
        assert obj["kind"] != "CustomResourceDefinition", obj["metadata"]["name"]
        assert "helm.sh/hook" not in obj["metadata"].get("annotations", {}), obj["metadata"]["name"]
        assert not (obj["kind"] == "Secret" and {"ca.key", "tls.key"} & obj.get("data", {}).keys())
    policy = one(resources, "ValidatingAdmissionPolicy", "gameplane-waker-wake-only")
    binding = one(resources, "ValidatingAdmissionPolicyBinding", "gameplane-waker-wake-only")
    assert policy["spec"]["failurePolicy"] == "Fail"
    assert binding["spec"]["policyName"] == policy["metadata"]["name"]
    assert "Deny" in binding["spec"]["validationActions"]
    for kind, name in (("PersistentVolumeClaim", "gameplane-api-data"), ("Namespace", "gameplane-games")):
        annotations = one(resources, kind, name)["metadata"]["annotations"]
        assert set(annotations["argocd.argoproj.io/sync-options"].split(",")) == {"Prune=false", "Delete=false"}
    # The operator makes the certificates, so the profile needs no Secret made by hand (spec 057).
    current = check_trust(resources, "gameplane-agent-ca", "gameplane-agent-client")
    rotated = objects(render("--set", "api.agentMTLS.caSecretRef.name=external-ca-v2",
                             "--set", "api.agentMTLS.clientCertRef.name=external-client-v2"))
    assert check_trust(rotated, "external-ca-v2", "external-client-v2") != current
    for capabilities, missing in (((), POLICY), ((POLICY,), BINDING), ((BINDING,), POLICY)):
        render(capabilities=capabilities, failure=missing)
    for path, value, reason in (
        ("api.agentMTLS.caSecretRef.name", "gameplane-agent-client", "distinct external"),
        ("api.agentMTLS.clientCertRef.name", "gameplane-agent-ca", "distinct external"),
        ("crds.autoApply.enabled", "true", "one external CRD owner"),
    ):
        render("--set", f"{path}={value}", failure=reason)
    handoff = objects(render("--is-upgrade", "--set", "api.storage.existingClaim=gameplane-api-data",
                             checkpoint="ab" * 32))
    assert not any(obj["kind"] == "PersistentVolumeClaim" and obj["metadata"]["name"] == "gameplane-api-data" for obj in handoff)
    api = one(handoff, "Deployment", "gameplane-api")
    assert api["spec"]["replicas"] == 1
    assert api["metadata"]["annotations"]["gameplane.local/access-reset-protocol"] == "1"
    claims = [vol["persistentVolumeClaim"]["claimName"] for vol in api["spec"]["template"]["spec"]["volumes"]
              if "persistentVolumeClaim" in vol]
    assert "gameplane-api-data" in claims


if __name__ == "__main__":
    main()
