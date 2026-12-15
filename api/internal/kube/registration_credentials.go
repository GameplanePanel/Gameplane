package kube

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// RegistrationExcludesCredential verifies that neither registration field
// points at a given Secret name. The name is reserved even if no Secret exists.
// An unreadable reference cannot authorize populating or deleting a Secret.
func RegistrationExcludesCredential(obj *unstructured.Unstructured, name string) bool {
	if obj == nil || obj.GetName() == "" || obj.GetNamespace() != "" || name == "" {
		return false
	}
	kc, _, err := unstructured.NestedString(obj.Object, "spec", "kubeconfigSecret", "name")
	if err != nil || kc == name {
		return false
	}
	gateway, _, err := unstructured.NestedString(obj.Object, "spec", "agentGateway", "tlsSecretRef", "name")
	return err == nil && gateway != name
}
