# Pick address pools, Secrets and the default namespace from a list

Fields that name something in your cluster now list what is there: the load
balancer address pool (New Server and server Settings), the Secret and key of
an environment variable, and the default namespace in Admin settings. You can
still type a name, and the field is a text box when the cluster cannot be read.
The panel gets read-only access to the address pools of MetalLB or Cilium for
this. On a registered cluster that takes [one optional
permission](docs/gateway-install.md#address-pool-names); without it
you type the pool's name.
[PR #1539](https://github.com/GameplanePanel/Gameplane/pull/1539)
