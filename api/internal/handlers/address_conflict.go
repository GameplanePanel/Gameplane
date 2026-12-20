package handlers

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const addressAssignment = "AddressAssignment"

// A load-balancer conflict is cluster-wide. The operator's message, its
// translation arguments and allocator diagnostics can name other workloads.
// Work on the response copy only, including for inventory and watch events.
func restrictAddressStatus(obj *unstructured.Unstructured) {
	status, _ := obj.Object["status"].(map[string]any)
	args, _ := status["conditionArgs"].(map[string]any)
	values, _ := args[addressAssignment].(map[string]any)
	if values["server"] != nil || values["serverUID"] != nil || values["detail"] != nil {
		delete(args, addressAssignment)
	}
	conditions, _ := status["conditions"].([]any)
	for _, raw := range conditions {
		c, _ := raw.(map[string]any)
		if c["type"] != addressAssignment {
			continue
		}
		var public map[string]string
		switch c["reason"] {
		case "AddressInUse":
			delete(args, addressAssignment)
			c["message"] = "The requested address is already in use."
		case "AllocationFailed":
			delete(args, addressAssignment)
			message, _ := c["message"].(string)
			lower := strings.ToLower(message)
			public = map[string]string{"cause": "allocation_failed"}
			c["message"] = "The address manager could not allocate an address."
			if strings.Contains(lower, "no available addresses") || strings.Contains(lower, "no available ips") ||
				strings.Contains(lower, "pool is exhausted") {
				public["cause"] = "pool_exhausted"
				c["message"] = "The requested pool has no available addresses."
			}
		case "PoolNotFound":
			// A provider may include the names of proposed Services in its error.
			delete(args, addressAssignment)
			c["message"] = "The requested address pool was not found."
			public = map[string]string{"cause": "pool_missing"}
			if pool := strAt(obj, "spec", "networking", "addressPool"); pool != "" {
				c["message"] = fmt.Sprintf("The requested address pool %q was not found.", pool)
				public = map[string]string{"pool": pool}
			}
		}
		if public != nil {
			_ = unstructured.SetNestedStringMap(obj.Object, public, "status", "conditionArgs", addressAssignment)
		}
	}
}

// A detail request can restore the link only for a live, independently
// readable contender. The structured arguments must describe the current
// generation. Never use a free-form message as a Kubernetes lookup key.
type addressConflict struct {
	pin                kube.WorkloadClientPin
	holder             access.Server
	address, reference string
}

func conflictInputs(obj *unstructured.Unstructured) (string, string) {
	address := strAt(obj, "spec", "networking", "address")
	if address == "" || strAt(obj, "status", "conditionArgs", addressAssignment, "address") != address {
		return "", ""
	}
	rows, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	found := false
	for _, raw := range rows {
		c, _ := raw.(map[string]any)
		if c["type"] != addressAssignment {
			continue
		}
		if found || c["reason"] != "AddressInUse" || c["status"] != "False" || c["observedGeneration"] != obj.GetGeneration() {
			return "", ""
		}
		found = true
	}
	if !found {
		return "", ""
	}
	return address, strAt(obj, "status", "conditionArgs", addressAssignment, "server")
}

func lookupAddressConflict(ctx context.Context, k *kube.Client, source access.Binding) *addressConflict {
	rt := access.RuntimeFrom(ctx)
	if !source.Snapshot.FullBaselineRead() || !accessRuntimeReady(rt) {
		return nil
	}
	address, ref := conflictInputs(source.Server.Object)
	if ref == "" {
		return nil
	}
	t := source.Server.Target
	ns, name, qualified := strings.Cut(ref, "/")
	if !qualified {
		ns, name = t.Namespace, ref
	}
	if !scope.Allowed(ns) || len(validation.IsDNS1123Label(ns)) != 0 || !validServerName(name) || (ns == t.Namespace && name == t.Name) {
		return nil
	}
	pin := rt.Registry.PinWorkloadClient(t.Cluster)
	if pin.Client() != k {
		return nil
	}
	holder, err := rt.Resolve(ctx, t.Cluster, ns, name)
	if err != nil || holder.Target.RegistrationUID != t.RegistrationUID ||
		(ns == t.Namespace && holder.Target.NamespaceUID != t.NamespaceUID) || !contendsForAddress(holder.Object, address) {
		return nil
	}
	return &addressConflict{pin: pin, holder: holder, address: address, reference: ref}
}

// Match the operator's findAddressConflict, excluding tunnel endpoints.
func contendsForAddress(obj *unstructured.Unstructured, address string) bool {
	if address == "" {
		return false
	}
	if strAt(obj, "spec", "networking", "address") == address {
		return true
	}
	if strAt(obj, "spec", "networking", "expose") != "LoadBalancer" {
		return false
	}
	rows, _, _ := unstructured.NestedSlice(obj.Object, "status", "endpoints")
	for _, raw := range rows {
		endpoint, _ := raw.(map[string]any)
		if provider := endpoint["tunnelProvider"]; provider != nil && provider != "" {
			continue
		}
		held := endpoint["serviceAddress"]
		if held == address || (held == nil || held == "") && endpoint["host"] == address {
			return true
		}
	}
	return false
}

// Reload the holder's policy after the source read, with no further cluster
// requests. The UID belongs to the holder, never to the server being edited.
func (c *addressConflict) include(ctx context.Context, source access.Binding, out *unstructured.Unstructured) {
	if c == nil || !source.Snapshot.FullBaselineRead() {
		return
	}
	rt := access.RuntimeFrom(ctx)
	address, ref := conflictInputs(source.Server.Object)
	if !accessRuntimeReady(rt) || address != c.address || ref != c.reference {
		return
	}
	t := c.holder.Target
	snapshot, err := access.ReloadForCaller(ctx, rt.Store, source.Snapshot.UserID, t)
	view := access.Request{Action: "server.view", Operation: access.Projection("server.view")}
	if err != nil || snapshot.Decide(view, c.holder.Gates(ctx)).Status != access.Permitted ||
		!c.pin.Current(rt.Registry, t.Cluster) || ctx.Err() != nil {
		return
	}
	args := map[string]string{"address": address, "server": ref, "serverUID": t.UID}
	if err := unstructured.SetNestedStringMap(out.Object, args, "status", "conditionArgs", addressAssignment); err != nil {
		return
	}
	status, _ := out.Object["status"].(map[string]any)
	conditions, _ := status["conditions"].([]any)
	for _, raw := range conditions {
		if row, ok := raw.(map[string]any); ok && row["type"] == addressAssignment {
			row["message"] = fmt.Sprintf("Requested address %q is already in use by GameServer %q.", address, ref)
		}
	}
}
