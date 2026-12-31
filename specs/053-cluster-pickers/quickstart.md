# Quickstart: validate spec 053 on the test cluster

Prerequisites: the test cluster (never a real install) running the implementation build, an admin login, and MetalLB with `operator.addressManager=metallb`. Expected details: [contracts/api.md](contracts/api.md), [contracts/ui.md](contracts/ui.md).

Use address ranges that are free on that network. The two below are documentation ranges, enough to see names and assignment but not to reach a server.

```sh
kubectl apply -f - <<'YAML'
apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata: { name: walk-lan, namespace: metallb-system }
spec: { addresses: [192.0.2.10-192.0.2.20], autoAssign: false }
---
apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata: { name: walk-public, namespace: metallb-system }
spec: { addresses: [198.51.100.0/28], autoAssign: false }
YAML
```

1. **Pick a pool.** New Server → Network → LoadBalancer → Address pool. Expect "Let the address manager choose" first, both pools with their ranges, "Type a name" last. Pick `walk-lan`, create `walk-a`: `kubectl -n gameplane-games get svc walk-a` shows an address from 192.0.2.10-20.
2. **Change it.** `walk-a` → Settings → Networking: `walk-lan` is selected. Pick `walk-public`, save: the address changes range.
3. **Not found.** Delete the pool `walk-public`, open the settings again: the name is still shown, marked not found. Save without changes: `kubectl get gameserver walk-a -o yaml` still has it.
4. **Type a name.** Choose "Type a name", enter `nope`, save: accepted as today, and the server reports the pool was not found.
5. **No permission.** Remove the `metallb.io` rule from the ClusterRole `<release>-api-read` and reopen: a text box with a note and Retry, and the rest of the form works. Restore the rule and press Retry: the dropdown is back.
6. **Server Secret.** Give `walk-a` one Secret and leave another unowned:

   ```sh
   uid=$(kubectl -n gameplane-games get gameserver walk-a -o jsonpath='{.metadata.uid}')
   kubectl -n gameplane-games create secret generic walk-other --from-literal=x=1
   kubectl -n gameplane-games create secret generic walk-own --from-literal=password=p --from-literal=token=t
   kubectl -n gameplane-games patch secret walk-own --type=merge -p "{\"metadata\":{\"ownerReferences\":[{\"apiVersion\":\"gameplane.local/v1alpha1\",\"kind\":\"GameServer\",\"name\":\"walk-a\",\"uid\":\"$uid\"}]}}"
   ```

   Settings → Environment → Add from secret: `walk-own` is listed and `walk-other` is not; the key dropdown holds `password` and `token`. The browser's network tab shows no value. Saving works.
7. **Limited user.** As a member who may change only the address pool of `walk-a`, the settings page offers the same dropdown. As a user who can only read servers, `GET /address-pools`, `/servers/walk-a/address-pools`, `/servers/walk-a/secrets` and `/admin/config/general/namespaces` are all refused without a name.
8. **Namespaces.** Admin settings → General → Default namespace holds exactly the games namespaces.
9. **Remote cluster.** In the wizard, pick a pool, then switch to a remote cluster without the optional grant: the pool is cleared and the field is a text box. Apply the grant from `docs/gateway-install.md` and press Retry: the remote pools are listed.

Clean up: delete `walk-a`, then `kubectl -n gameplane-games delete secret walk-other --ignore-not-found` and `kubectl -n metallb-system delete ipaddresspool walk-lan walk-public --ignore-not-found`.

Cilium has no walk step unless a Cilium cluster is available; its parsing is covered by API tests.
