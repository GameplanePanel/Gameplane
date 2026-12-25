package handlers

import (
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const externalDNSTarget = "external-dns.alpha.kubernetes.io/target"

func serverBodyWithAnnotations(name string, annotations any) map[string]any {
	networking := map[string]any{"hostname": "play.example.com"}
	if annotations != nil {
		networking["serviceAnnotations"] = annotations
	}
	return map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": "gameplane-games"},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
			"networking":  networking,
		},
	}
}

func targetAnnotation(address string) map[string]any {
	return map[string]any{externalDNSTarget: address}
}

// A user who is not an admin cannot put annotations on a server's Service,
// neither on an existing server nor on a new one.
func TestResources_Security_ServiceAnnotationsNeedAdmin(t *testing.T) {
	r := mountResourcesRouter(fakeKubeClient(newServerObj("gameplane-games", "alpha")))
	evil := targetAnnotation("198.51.100.66")
	createOnly := userWithPerms(map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {"gameplane-games": {"servers:create": {}}},
	})

	rr := doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithAnnotations("alpha", evil), testOperatorUser())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("operator PUT with annotations: got %d %s, want 403", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "POST", "/servers/", serverBodyWithAnnotations("delta", evil), testOperatorUser())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("operator POST with annotations: got %d %s, want 403", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "POST", "/servers/", serverBodyWithAnnotations("delta", evil), createOnly)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("create-only POST with annotations: got %d %s, want 403", rr.Code, rr.Body)
	}

	rr = doWithUser(t, r, "POST", "/servers/", serverBodyWithAnnotations("delta", nil), testOperatorUser())
	if rr.Code != http.StatusCreated {
		t.Fatalf("operator POST without annotations: got %d %s, want 201", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithAnnotations("alpha", evil), testAdminUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("admin PUT with annotations: got %d %s, want 200", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "POST", "/servers/", serverBodyWithAnnotations("echo", evil), testAdminUser())
	if rr.Code != http.StatusCreated {
		t.Fatalf("admin POST with annotations: got %d %s, want 201", rr.Code, rr.Body)
	}
}

// A clone copies the source's annotations, so it is refused like a create.
func TestLifecycle_CloneWithServiceAnnotationsNeedsAdmin(t *testing.T) {
	src := &unstructured.Unstructured{Object: serverBodyWithAnnotations("alpha", targetAnnotation("203.0.113.5"))}
	r := mountLifecycleRouter(fakeKubeClient(src))

	rr := doWithUser(t, r, "POST", "/servers/alpha:clone", map[string]any{"newName": "beta"}, testOperatorUser())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("operator clone: got %d %s, want 403", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "POST", "/servers/alpha:clone", map[string]any{"newName": "beta"}, testAdminUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("admin clone: got %d %s, want 200", rr.Code, rr.Body)
	}
}

// The annotations an admin set stay when another user edits the server.
func TestProtectServiceAnnotations(t *testing.T) {
	const adminAddress = "203.0.113.5"
	extra := targetAnnotation(adminAddress)
	extra["team"] = "ops"

	cases := []struct {
		name    string
		live    any // nil: the live server has no annotations
		desired any
		refused bool
		kept    bool // the result carries the admin's annotation
	}{
		{name: "unchanged", live: targetAnnotation(adminAddress), desired: targetAnnotation(adminAddress), kept: true},
		{name: "left out", live: targetAnnotation(adminAddress), kept: true},
		{name: "sent empty", live: targetAnnotation(adminAddress), desired: map[string]any{}, kept: true},
		{name: "changed", live: targetAnnotation(adminAddress), desired: targetAnnotation("198.51.100.66"), refused: true},
		{name: "one added", live: targetAnnotation(adminAddress), desired: extra, refused: true},
		{name: "one removed", live: extra, desired: targetAnnotation(adminAddress), refused: true},
		{name: "first one added", desired: targetAnnotation("198.51.100.66"), refused: true},
		{name: "not an object", desired: "x", refused: true},
		{name: "none on either side"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			live := &unstructured.Unstructured{Object: serverBodyWithAnnotations("alpha", tc.live)}
			desired := &unstructured.Unstructured{Object: serverBodyWithAnnotations("alpha", tc.desired)}
			err := protectServiceAnnotations(desired, live)
			if (err != nil) != tc.refused {
				t.Fatalf("err = %v, want refused = %v", err, tc.refused)
			}
			if tc.refused {
				return
			}
			got, _, _ := unstructured.NestedString(desired.Object, "spec", "networking", "serviceAnnotations", externalDNSTarget)
			if (got == adminAddress) != tc.kept {
				t.Fatalf("annotation = %q, want kept = %v", got, tc.kept)
			}
		})
	}

	live := &unstructured.Unstructured{Object: serverBodyWithAnnotations("alpha", targetAnnotation(adminAddress))}
	noNetworking := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{}}}
	if err := protectServiceAnnotations(noNetworking, live); err != nil {
		t.Fatalf("spec without networking refused: %v", err)
	}
	got, _, _ := unstructured.NestedString(noNetworking.Object, "spec", "networking", "serviceAnnotations", externalDNSTarget)
	if got != adminAddress {
		t.Fatalf("spec without networking lost the live annotations: %q", got)
	}
}

// Every permission on the server's own namespace is enough; every permission
// on another cluster is not.
func TestResources_Security_ServiceAnnotationsWildcardScope(t *testing.T) {
	r := mountResourcesRouter(fakeKubeClient(newServerObj("gameplane-games", "alpha")))
	body := serverBodyWithAnnotations("alpha", targetAnnotation("203.0.113.5"))

	otherCluster := userWithPerms(map[string]map[string]map[string]struct{}{
		"other-cluster":      {"*": {"*": {}}},
		scope.DefaultCluster: {"gameplane-games": {"servers:read": {}, "servers:write": {}}},
	})
	rr := doWithUser(t, r, "PUT", "/servers/alpha", body, otherCluster)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("PUT with * on another cluster: got %d %s, want 403", rr.Code, rr.Body)
	}

	namespaceAdmin := userWithPerms(map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {"gameplane-games": {"*": {}}},
	})
	rr = doWithUser(t, r, "PUT", "/servers/alpha", body, namespaceAdmin)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT with * on the namespace: got %d %s, want 200", rr.Code, rr.Body)
	}
}

// A spec whose networking block is not an object is refused, so its
// annotations never pass unchecked.
func TestProtectServiceAnnotationsMalformedSpec(t *testing.T) {
	withNetworking := func(networking any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"networking": networking}}}
	}
	live := &unstructured.Unstructured{Object: serverBodyWithAnnotations("alpha", targetAnnotation("203.0.113.5"))}

	if err := protectServiceAnnotations(withNetworking("x"), live); err == nil {
		t.Error("networking as a string accepted")
	}
	if err := protectServiceAnnotations(withNetworking(nil), live); err == nil {
		t.Error("null networking dropped the live annotations without an error")
	}
	if err := protectServiceAnnotations(withNetworking(map[string]any{}), withNetworking("x")); err == nil {
		t.Error("unreadable live annotations ignored")
	}
}
