//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestDNS_PublishPermission checks who may give a server a name in a connected
// zone: a server editor may not, not even with dns:publish for another zone,
// until a role grants dns:publish for that zone.
func TestDNS_PublishPermission(t *testing.T) {
	t.Parallel()
	ensureDNSFixture(t)

	suffix := strconv.FormatInt(time.Now().UnixNano()%1e10, 10)
	tmpl := "e2e-dns-perm-tmpl-" + suffix
	gs := "e2e-dns-perm-gs-" + suffix
	role := "e2e-dns-perm-role-" + suffix
	host := gs + "." + dnsRFCZone

	zoneUID := func(zone string) string {
		t.Helper()
		obj, err := envInstance.Dyn.Resource(dnsZoneGVR).Get(t.Context(), dnsZoneObjectName(zone), metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get DNSZone of %s: %v", zone, err)
		}
		return string(obj.GetUID())
	}
	granted, other := zoneUID(dnsRFCZone), zoneUID(dnsHostedZone)

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	call := func(what string, c *APIClient, method, path string, body any, want int) []byte {
		t.Helper()
		resp, out, err := c.Do(method, path, body)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: status=%d want=%d body=%s", what, resp.StatusCode, want, out)
		}
		return out
	}

	perms := []string{"servers:read", "servers:write", "templates:read"}
	call("create role", admin, http.MethodPost, "/roles", map[string]any{
		"name": role, "description": "DNS publish permission test", "permissions": perms,
	}, http.StatusCreated)
	t.Cleanup(func() {
		if r, _, _ := admin.Delete("/roles/" + role); r != nil {
			_ = r.Body.Close()
		}
	})
	userName, userPW, userID := envInstance.CreateUser(t, admin, role, "e2e-dns-perm")
	t.Cleanup(func() {
		if r, _, _ := admin.Delete("/users/" + userID); r != nil {
			_ = r.Body.Close()
		}
	})
	user := envInstance.APIClient(t, userName, userPW)
	defer user.Close()

	applyDNSTemplate(t, tmpl)
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameServerGVR).Namespace(dnsGamesNS).Delete(context.Background(), gs, metav1.DeleteOptions{})
	})
	server := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": gs, "namespace": dnsGamesNS},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": tmpl},
			"networking":  map[string]any{"hostname": host},
		},
	}
	refused := func(what string) {
		t.Helper()
		if body := call(what, user, http.MethodPost, "/servers", server, http.StatusForbidden); !strings.Contains(string(body), "requires the dns:publish permission for that zone") {
			t.Fatalf("%s: refused for another reason: %s", what, body)
		}
	}
	selectZone := func(uid string) {
		t.Helper()
		call("grant dns:publish", admin, http.MethodPatch, "/roles/"+role, map[string]any{
			"permissions": append([]string{"dns:publish"}, perms...),
			"selections":  map[string][]string{"dns:publish": {uid}},
		}, http.StatusOK)
	}

	refused("editor without dns:publish")
	selectZone(other)
	refused("editor with another zone")
	selectZone(granted)
	call("editor with the zone", user, http.MethodPost, "/servers", server, http.StatusCreated)

	live, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(dnsGamesNS).Get(t.Context(), gs, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get gameserver %s: %v", gs, err)
	}
	if got, _, _ := unstructured.NestedString(live.Object, "spec", "networking", "hostname"); got != host {
		t.Fatalf("stored hostname = %q, want %q", got, host)
	}
}
