#!/usr/bin/env python3
"""Check the policy that refuses to delete a GameTemplate while a server uses it."""
from check_gateway import one, render


def main():
    name = "template-in-use.panel.games-system"
    objects = render(release="panel", namespace="games-system", kube_version="1.30.0")
    policy = one(objects, "ValidatingAdmissionPolicy", name)["spec"]
    assert policy["failurePolicy"] == "Fail"
    assert policy["matchConstraints"]["resourceRules"] == [{
        "apiGroups": ["gameplane.local"], "apiVersions": ["*"], "operations": ["DELETE"],
        "resources": ["gametemplates"], "scope": "Cluster"}]
    # The operator removes a Module's template after its own check.
    exempt, = policy["matchConditions"]
    assert exempt["expression"] == "request.userInfo.username != 'system:serviceaccount:games-system:gameplane-operator'"
    rule, = policy["validations"]
    assert "oldObject.status.inUseCount == 0" in rule["expression"]
    # The API shows the text of an Invalid answer only.
    assert rule["reason"] == "Invalid"
    binding = one(objects, "ValidatingAdmissionPolicyBinding", name)["spec"]
    assert binding == {"policyName": name, "validationActions": ["Deny"]}


if __name__ == "__main__":
    main()
