"""Turn the install record of a rendered main chart into add-on values (spec 058).

A render without a cluster cannot look the record up, so an add-on takes the
same facts from its main.* values. Checks that render the main chart and an
add-on together use this, so both see one install.

    helm template gameplane charts/gameplane ... | python3 charts/tests/install_values.py > main.yaml
    helm template gameplane-monitoring charts/gameplane-monitoring --values main.yaml ...
"""
import sys

import yaml

TEXTS = (
    "version", "gamesNamespaces", "protectedNamespaces", "podSecurityVersion", "controlPlaneNamespace",
    "apiServerCIDRs", "kubeletCIDRs", "privateCIDRs", "ciliumPolicies",
)
BOOLEANS = ("networkPolicies", "apiEnabled", "operatorEnabled", "standalone", "captureEnabled", "databaseBackup")


def install_values(objects):
    """Return the add-on values that describe the main install in objects."""
    record = next(obj["data"] for obj in objects if obj["kind"] == "ConfigMap" and obj["metadata"]["name"] == "gameplane-install")
    main = {key: record[key] for key in TEXTS}
    main.update({key: record[key] == "true" for key in BOOLEANS})
    main["databaseInstances"] = int(record["databaseInstances"])
    return {"main": main, "image": {"registry": record["imageRegistry"], "tag": record["imageTag"]}}


if __name__ == "__main__":
    yaml.safe_dump(install_values([obj for obj in yaml.safe_load_all(sys.stdin) if obj]), sys.stdout)
