# gameplane-dns

Gameplane add-on chart: the DNS hub and the record managers that publish DNS
records for game servers at Cloudflare, OVH, Hetzner, an RFC 2136 server or a
zone hosted in the cluster.

It needs a Gameplane install of the same version, with the operator, in the same
namespace, and must be installed under its own name:

```sh
helm install gameplane-dns \
  oci://ghcr.io/gameplanepanel/charts/gameplane-dns \
  --version <Gameplane version> -n gameplane-system \
  --set managers.cloudflare.enabled=true
```

The operator notices the add-on within two minutes and starts building records;
the main release is not touched. The chart follows the main install's network
policy settings, so run `helm upgrade` on it again after changing them there.

`helm uninstall gameplane-dns` keeps the cluster identity, the credential
namespaces and every record at your provider.

Install it with Helm itself: the chart generates its certificates at install
time, so a render without a cluster (`helm template`, Argo CD) is refused.

Every setting, and how to connect a zone: [docs/dns.md](../../docs/dns.md).
