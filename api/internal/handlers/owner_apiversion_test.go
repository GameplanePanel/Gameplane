package handlers

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Only an owner reference of the Gameplane API group makes a Secret
// server-owned: a GameServer kind of another group, or one with no
// apiVersion, does not.
func TestIsServerOwnedSecretObject_RequiresGameplaneAPIVersion(t *testing.T) {
	for apiVersion, want := range map[string]bool{
		"gameplane.local/v1alpha1": true,
		"other.example/v1":         false,
		"gameplane.local/v2":       false,
		"":                         false,
	} {
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			OwnerReferences: []metav1.OwnerReference{{APIVersion: apiVersion, Kind: "GameServer", Name: "alpha", UID: "u1"}},
		}}
		if got := isServerOwnedSecretObject(sec, "alpha", "u1"); got != want {
			t.Errorf("apiVersion %q: owned = %v, want %v", apiVersion, got, want)
		}
	}
}
