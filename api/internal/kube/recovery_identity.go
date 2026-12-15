package kube

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// RecoveryServerUID is stamped by the API after checking the live server.
const RecoveryServerUID = "gameplane.local/access-server-uid"

// ChildServerUID reconciles the admission pin with immutable controller
// evidence, including records created before the admission pin was added.
// Both the panel and the remote gateway must agree on the same UID.
func ChildServerUID(kind string, obj *unstructured.Unstructured) string {
	if obj == nil {
		return ""
	}
	pin, _, err := unstructured.NestedString(obj.Object, "metadata", "annotations", RecoveryServerUID)
	if err != nil {
		return ""
	}
	var paths [][]string
	switch kind {
	case "backups":
		paths = [][]string{{"status", "captureManifest", "serverUID"}, {"spec", "origin", "serverUID"}}
	case "schedules":
		if owner := metav1.GetControllerOf(obj); owner != nil && owner.Kind == "GameServer" {
			name, _, _ := unstructured.NestedString(obj.Object, "spec", "serverRef", "name")
			if owner.APIVersion != "gameplane.local/v1alpha1" || owner.Name != name || owner.UID == "" || pin != "" && pin != string(owner.UID) {
				return ""
			}
			pin = string(owner.UID)
		}
	case "restores":
		paths = [][]string{{"status", "recoveryPlan", "targetUID"}}
	default:
		return ""
	}
	for _, path := range paths {
		uid, _, err := unstructured.NestedString(obj.Object, path...)
		if err != nil || uid != "" && pin != "" && pin != uid {
			return ""
		}
		if uid != "" {
			pin = uid
		}
	}
	return pin
}
