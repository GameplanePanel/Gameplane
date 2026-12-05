package scope

import "context"

// WorkloadIdentity pins the registration and, for exact grants, the live
// Kubernetes namespace. "*" denotes every managed namespace in this cluster.
type WorkloadIdentity struct {
	Cluster         string `json:"cluster"`
	Namespace       string `json:"namespace"`
	RegistrationUID string `json:"registrationUid"`
	NamespaceUID    string `json:"namespaceUid,omitempty"`
}

// Covers accepts only verified identities. A whole-cluster grant follows
// future namespaces in the same registration. An exact grant never follows
// a same-name replacement.
func (s WorkloadIdentity) Covers(target WorkloadIdentity) bool {
	if !s.Verified() || !target.Verified() || s.Cluster != target.Cluster || s.RegistrationUID != target.RegistrationUID {
		return false
	}
	return s.Namespace == "*" || s.Namespace == target.Namespace && s.NamespaceUID == target.NamespaceUID
}

// Verified checks that every generation required by this scope is present.
func (s WorkloadIdentity) Verified() bool {
	if s.Cluster == "" || s.Cluster == "*" || s.RegistrationUID == "" || s.Namespace == "" {
		return false
	}
	if s.Namespace == "*" {
		return s.NamespaceUID == ""
	}
	return s.NamespaceUID != ""
}

// WorkloadResolver resolves a currently registered workload target for
// enforcement, assignment and preview.
type WorkloadResolver interface {
	ResolveWorkloadScope(ctx context.Context, cluster, namespace string) (WorkloadIdentity, error)
}
