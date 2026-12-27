"""CI-only render checks for the MCP server add-on chart (spec 058).

The scope of its permissions is checked by
charts/gameplane-mcp-server/tests/mcp-server-rbac.sh.
"""
from check_addon_lib import VERSION, base, built, main_values, one, render as render_chart
from check_gateway import render as render_main

NAME = "gameplane-mcp-server"


def render(chart, values=None, failure=None, release=NAME, **main):
    return render_chart(chart, base(**{"main": main_values(**main), **(values or {})}), failure=failure, release=release)


def server(objects):
    return one(objects, "Deployment", NAME)["spec"]["template"]["spec"]["containers"][0]


def main():
    registry = "registry.example/gameplane"
    with built(NAME) as chart:
        objects = render(chart)
        # It speaks over stdio only.
        assert not [obj for obj in objects if obj["kind"] in ("Service", "Secret")]
        assert "ports" not in server(objects)
        assert one(objects, "ConfigMap", "gameplane-addon-mcp-server")["data"] == {"version": VERSION, "schema": "1"}
        assert (server(objects)["image"], server(objects)["imagePullPolicy"]) == (f"{registry}/mcp-server:edge", "Always")
        tagged = server(render(chart, {"image": {"registry": registry, "tag": "dev"}}))
        assert (tagged["image"], tagged["imagePullPolicy"]) == (f"{registry}/mcp-server:dev", "IfNotPresent"), tagged
        # It reads the cluster of the operator; the panel's API may run elsewhere.
        render(chart, apiEnabled=False)
        render(chart, standalone=True, operatorEnabled=False, failure="cannot run with a standalone panel")
        render(chart, release="mcp", failure=f'must be installed under the release name "{NAME}", not "mcp"')
        render(chart, {"enabled": True}, failure="dditional propert")
    assert not [obj for obj in render_main() if "mcp" in obj["metadata"]["name"]]
    print("MCP server add-on chart checks passed")


if __name__ == "__main__":
    main()
