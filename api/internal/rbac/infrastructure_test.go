package rbac

import (
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCaptureObjectRequiresBackendAndCurrentOwner(t *testing.T) {
	target := access.Target{Name: "match", Namespace: "arena", UID: "server-uid"}
	nc := &kube.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Namespace: "arena", OwnerReferences: []metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "match", UID: "server-uid"}}}}
	nc.Spec.ServerRef.Name = "match"
	for _, tt := range []struct {
		ann  map[string]string
		d    CaptureDuty
		want bool
	}{
		{nil, CaptureDuty{Server: true}, false}, {nil, CaptureDuty{Server: true, Node: true}, true},
		{map[string]string{kube.CaptureBackendAnnotation: "server"}, CaptureDuty{Server: true}, true},
		{map[string]string{kube.CaptureBackendAnnotation: "server", kube.NodeCaptureNamespaceAnnotation: "diagnostics"}, CaptureDuty{Server: true}, false},
		{map[string]string{kube.NodeCaptureNamespaceAnnotation: "diagnostics"}, CaptureDuty{Node: true}, true},
		{map[string]string{"gameplane.local/capture-pod-uid": "pod-uid"}, CaptureDuty{Node: true}, false},
	} {
		nc.Annotations = tt.ann
		if got := tt.d.Allows(target, nc); got != tt.want {
			t.Errorf("%v with %v = %v want %v", tt.ann, tt.d, got, tt.want)
		}
	}
	target.UID = "replacement"
	if (CaptureDuty{Server: true, Node: true}).Allows(target, nc) {
		t.Fatal("capture authorized after server replacement")
	}
}

func infrastructureUser(cl, ns string, keys ...string) *auth.User {
	perms := map[string]struct{}{}
	for _, key := range keys {
		perms[key] = struct{}{}
	}
	return &auth.User{Perms: map[string]map[string]map[string]struct{}{cl: {ns: perms}}}
}
func TestInfrastructureRoutesRequireExactViewAndTarget(t *testing.T) {
	ns := scope.DefaultNamespace
	moduleView := infrastructureUser("east", "*", "modules:install", "modules:installed:read", "modules:catalog:read")
	sourceEditor := infrastructureUser("east", "*", "moduleSources:read", "moduleSources:edit")
	provisioner := infrastructureUser("east", ns, "templates:use", "servers:create")
	for _, tt := range []struct {
		u            *auth.User
		method, path string
		want         bool
	}{
		{moduleView, "POST", "/modules?cluster=east", true},
		{moduleView, "POST", "/modules/sources?cluster=east", false},
		{moduleView, "PATCH", "/modules/a?cluster=east", false},
		{moduleView, "POST", "/modules?cluster=west", false},
		{infrastructureUser("east", ns, "modules:install", "modules:installed:read", "modules:catalog:read"), "POST", "/modules?cluster=east", false},
		{infrastructureUser("east", "*", "modules:manage"), "POST", "/modules?cluster=east", false},
		{sourceEditor, "PUT", "/modules/sources/a?cluster=east", true},
		{sourceEditor, "POST", "/modules/sources/a/upload?cluster=east", false},
		{provisioner, "POST", "/servers?cluster=east", true},
		{provisioner, "POST", "/servers?cluster=west", false},
		{infrastructureUser("east", ns, "servers:create"), "POST", "/servers?cluster=east", false},
		{infrastructureUser("east", ns, "destinations:read", "destinations:delete"), "DELETE", "/backup-destinations/backups?cluster=east", true},
		{infrastructureUser("east", ns, "destinations:read", "destinations:edit"), "DELETE", "/backup-destinations/backups?cluster=east", false},
		{infrastructureUser("east", ns, "destinations:delete"), "DELETE", "/backup-destinations/backups?cluster=east", false},
		{infrastructureUser("east", ns, "destinations:replaceCredential"), "POST", "/backup-destinations?cluster=east", false},
	} {
		matched, allowed := InfrastructureRoute(tt.u, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))
		if !matched || allowed != tt.want {
			t.Errorf("%s %s matched=%v allowed=%v want %v", tt.method, tt.path, matched, allowed, tt.want)
		}
	}
}
func TestCaptureMetadataAndBackendScope(t *testing.T) {
	ns := scope.DefaultNamespace
	for _, tt := range []struct {
		u     *auth.User
		route string
		want  CaptureDuty
	}{
		{infrastructureUser("east", ns, "captures:server:read"), ":captures", CaptureDuty{Server: true}},
		{infrastructureUser("east", ns, "captures:server:read"), ":capture-file", CaptureDuty{}},
		{infrastructureUser("east", ns, "captures:manage"), ":capture-file", CaptureDuty{Server: true}},
		{infrastructureUser("east", ns, "captures:node:read", "captures:node:download"), ":capture-file", CaptureDuty{}},
		{infrastructureUser("east", "*", "captures:node:read", "captures:node:download"), ":capture-file", CaptureDuty{Node: true}},
	} {
		got, ok := captureDuty(httptest.NewRequestWithContext(t.Context(), "GET", "/servers/match"+tt.route, nil), tt.u, "match", "east", ns)
		if !ok || got != tt.want {
			t.Errorf("%s got %+v, want %+v", tt.route, got, tt.want)
		}
	}
}
