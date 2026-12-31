# Contract: chart and permissions

- **ConfigMap** `gameplane-address-manager`, rendered when the operator is enabled, in the namespace of `gameplane-security-settings`. Keys in [../data-model.md](../data-model.md). Rendered from values on every upgrade; the API never writes it.
- **API, home cluster**: nothing new for the ConfigMap, the API already reads ConfigMaps in that namespace; `get`, `list` on `metallb.io/ipaddresspools` only with `addressManager: metallb`; `get`, `list` on `cilium.io/ciliumloadbalancerippools` only with `addressManager: cilium`.
- **Remote clusters**: nothing is granted automatically. `docs/gateway-install.md` gains an optional grant with the same three rules. Without it the address pool field is a text box.
- **No new Helm value.** No grant on Secrets or namespaces is added, and no write verb anywhere.
- **Operator**: no code change and no new permission.
