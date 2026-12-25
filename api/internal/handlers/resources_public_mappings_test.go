package handlers

import (
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func serverBodyWithMappings(name string, mappings []any) map[string]any {
	dns := map[string]any{"publish": true}
	if mappings != nil {
		dns["publicMappings"] = mappings
	}
	return map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": "gameplane-games"},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
			"networking": map[string]any{
				"hostname": "play.example.com",
				"dns":      dns,
			},
		},
	}
}

func publicMapping(address string) []any {
	return []any{map[string]any{"port": "game", "address": address, "publicPort": int64(40000)}}
}

// A user who is not an admin cannot point a server's DNS records at an
// address of their choice.
func TestResources_Security_PublicMappingsNeedAdmin(t *testing.T) {
	k := fakeKubeClient(newServerObj("gameplane-games", "alpha"))
	r := mountResourcesRouter(k)

	rr := doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithMappings("alpha", publicMapping("198.51.100.66")), testOperatorUser())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("operator PUT with publicMappings: got %d %s, want 403", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "POST", "/servers/", serverBodyWithMappings("delta", publicMapping("198.51.100.66")), testOperatorUser())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("operator POST with publicMappings: got %d %s, want 403", rr.Code, rr.Body)
	}

	// Without a mapping the same user may set the hostname.
	rr = doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithMappings("alpha", nil), testOperatorUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("operator PUT without publicMappings: got %d %s, want 200", rr.Code, rr.Body)
	}

	rr = doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithMappings("alpha", publicMapping("203.0.113.5")), testAdminUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("admin PUT with publicMappings: got %d %s, want 200", rr.Code, rr.Body)
	}
}

// The mappings an admin set stay when another user edits the server: sent
// back unchanged they are accepted, left out they are kept, changed or
// emptied they are refused.
func TestProtectPublicMappingsKeepsAdminValue(t *testing.T) {
	live := &unstructured.Unstructured{Object: serverBodyWithMappings("alpha", publicMapping("203.0.113.5"))}

	same := &unstructured.Unstructured{Object: serverBodyWithMappings("alpha", publicMapping("203.0.113.5"))}
	if err := protectPublicMappings(same, live); err != nil {
		t.Fatalf("unchanged mappings refused: %v", err)
	}

	omitted := &unstructured.Unstructured{Object: serverBodyWithMappings("alpha", nil)}
	if err := protectPublicMappings(omitted, live); err != nil {
		t.Fatalf("omitted mappings refused: %v", err)
	}
	kept, _, _ := unstructured.NestedSlice(omitted.Object, "spec", "networking", "dns", "publicMappings")
	if len(kept) != 1 || kept[0].(map[string]any)["address"] != "203.0.113.5" {
		t.Fatalf("kept mappings = %v, want the live ones", kept)
	}

	emptied := &unstructured.Unstructured{Object: serverBodyWithMappings("alpha", []any{})}
	if err := protectPublicMappings(emptied, live); err != nil {
		t.Fatalf("emptied mappings refused: %v", err)
	}
	kept, _, _ = unstructured.NestedSlice(emptied.Object, "spec", "networking", "dns", "publicMappings")
	if len(kept) != 1 {
		t.Fatalf("an empty list removed the live mappings: %v", kept)
	}

	changed := &unstructured.Unstructured{Object: serverBodyWithMappings("alpha", publicMapping("198.51.100.66"))}
	if err := protectPublicMappings(changed, live); err == nil {
		t.Fatal("changed mappings accepted")
	}

	noDNS := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"templateRef": map[string]any{"name": "minecraft"}}}}
	if err := protectPublicMappings(noDNS, live); err != nil {
		t.Fatalf("spec without networking refused: %v", err)
	}
	kept, _, _ = unstructured.NestedSlice(noDNS.Object, "spec", "networking", "dns", "publicMappings")
	if len(kept) != 1 {
		t.Fatalf("spec without networking lost the live mappings: %v", kept)
	}

	if err := protectPublicMappings(&unstructured.Unstructured{Object: serverBodyWithMappings("new", nil)}, nil); err != nil {
		t.Fatalf("create without mappings refused: %v", err)
	}
}
