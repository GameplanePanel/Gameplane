package rbac

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestSFTPRegistrationDiscoverySeparatesGenerationAndDuties(t *testing.T) {
	p := ClusterSFTPPolicy{workload: []auth.WorkloadGrants{
		{Scope: scope.WorkloadIdentity{Cluster: "lab", Namespace: "*", RegistrationUID: "lab-v1"}, Permissions: []string{"sftp:endpoint:read"}},
		{Scope: scope.WorkloadIdentity{Cluster: "test", Namespace: "*", RegistrationUID: "test-v2"}, Permissions: []string{"sftp:tokens:issue"}},
		{Scope: scope.WorkloadIdentity{Cluster: "games", Namespace: "arena", RegistrationUID: "games-v1", NamespaceUID: "arena-uid"}, Permissions: []string{"sftp:tokens:read"}},
	}}
	if !p.CanRead("lab", "lab-v1") || p.allows("lab", "lab-v1", "sftp:tokens:read") {
		t.Fatal("endpoint metadata and service-token metadata were conflated")
	}
	for _, row := range [][2]string{{"lab", "lab-v2"}, {"test", "test-v2"}, {"games", "games-v1"}, {"other", "lab-v1"}} {
		if p.CanRead(row[0], row[1]) {
			t.Fatalf("disclosed registration %v", row)
		}
	}
	p.broad = true
	if !p.CanRead("lab", "lab-v2") || !p.allows("lab", "lab-v2", "sftp:tokens:issue") || p.CanRead("lab", "") {
		t.Fatal("broad management requires a verified registration")
	}
}
