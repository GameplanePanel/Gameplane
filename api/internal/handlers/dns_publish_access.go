package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// dnsPublishKey is the fleet permission to publish server names in selected
// DNS zones. A selection holds DNSZone UIDs of the server's cluster.
const dnsPublishKey = "dns:publish"

// errDNSZonesUnavailable is returned when the zones of the server's cluster
// cannot be read, so nobody can tell whether the name belongs to one.
var errDNSZonesUnavailable = errors.New("the cluster's DNS zones cannot be checked right now")

// listDNSZones returns the DNSZones of k's cluster. A cluster without the DNS
// layer (no CRD, or no access for the API's service account) has none.
func listDNSZones(ctx context.Context, k *kube.Client) ([]unstructured.Unstructured, error) {
	list, err := k.Dynamic.Resource(kube.GVRDNSZone).List(ctx, metav1.ListOptions{})
	switch {
	case meta.IsNoMatchError(err), apierrors.IsNotFound(err), dnsZonesDenied(err):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("list DNS zones: %w", err)
	case list == nil:
		return nil, errors.New("list DNS zones: no list returned")
	}
	return list.Items, nil
}

func canonicalDNSName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// dnsZoneOf returns the zone the DNS hub publishes name in: the longest
// matching suffix on a label boundary. A paused zone still matches. It
// returns nil when no zone covers the name.
func dnsZoneOf(name string, zones []unstructured.Unstructured) *unstructured.Unstructured {
	name = canonicalDNSName(name)
	var best *unstructured.Unstructured
	longest := 0
	for i := range zones {
		apex := canonicalDNSName(strAt(&zones[i], "spec", "zone"))
		if apex == "" || len(apex) <= longest || name != apex && !strings.HasSuffix(name, "."+apex) {
			continue
		}
		best, longest = &zones[i], len(apex)
	}
	return best
}

// publishedDNSName returns the name obj asks Gameplane to publish, or "" when
// it sets no hostname or turned publication off. A hostname the operator takes
// from its template defaults was chosen by the installation, not by a user.
func publishedDNSName(obj *unstructured.Unstructured) string {
	if obj == nil {
		return ""
	}
	if publish, set, err := unstructured.NestedBool(obj.Object, "spec", "networking", "dns", "publish"); err == nil && set && !publish {
		return ""
	}
	return canonicalDNSName(strAt(obj, "spec", "networking", "hostname"))
}

// validateDNSName refuses a save that would publish a new name in a connected
// DNS zone without dns:publish for that zone. prior is the live server, or the
// source of a CSI restore, whose published name may stay. Names outside every
// zone, and names that are cleared or no longer published, need no permission.
func validateDNSName(ctx context.Context, k *kube.Client, cl, ns string, desired, prior *unstructured.Unstructured) error {
	name := publishedDNSName(desired)
	if name == "" || name == publishedDNSName(prior) {
		return nil
	}
	zones, err := listDNSZones(ctx, k)
	if err != nil {
		return fmt.Errorf("%w: %w", errDNSZonesUnavailable, err)
	}
	zone := dnsZoneOf(name, zones)
	if zone == nil {
		return nil
	}
	allowed, err := mayPublishInZone(ctx, k, cl, ns, string(zone.GetUID()))
	if err != nil || !allowed {
		return messages.New("server.dns.publish_forbidden", map[string]any{
			"hostname": name, "zone": canonicalDNSName(strAt(zone, "spec", "zone")),
		})
	}
	return nil
}

// mayPublishInZone checks the original credential, the current grant and its
// zone selection together. Holders of every permission on the server's
// namespace need no selection.
func mayPublishInZone(ctx context.Context, k *kube.Client, cl, ns, zoneUID string) (bool, error) {
	rt := access.RuntimeFrom(ctx)
	caller := auth.UserFromContext(ctx)
	if !accessRuntimeReady(rt) || !isPanelSession(ctx) || caller.ID <= 0 || zoneUID == "" || cl == "" || ns == "" || ns == "*" {
		return false, errScopeDenied
	}
	var zones map[string]bool
	actor, err := currentWorkloadRead(ctx, rt, k, cl, ns, workloadReadCheck{verify: func(id scope.WorkloadIdentity, q db.Reader) error {
		if !caller.Can(dnsPublishKey, true, cl, ns) {
			return nil
		}
		var err error
		zones, err = auth.SelectedFleetTargets(ctx, q, caller.ID, id, dnsPublishKey)
		return err
	}})
	if err != nil {
		return false, err
	}
	if actor == nil || !actor.Can(dnsPublishKey, true, cl, ns) {
		return false, nil
	}
	return actor.IsPrimaryAdmin() || actor.Can("*", true, cl, ns) || zones[zoneUID], nil
}
