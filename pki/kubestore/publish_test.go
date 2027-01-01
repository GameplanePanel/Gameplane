package kubestore

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/pki/issuer"
)

func TestPublishWritesOnlyWhatChanged(t *testing.T) {
	client := fake.NewClientset()
	store := New(client, "system")
	for _, step := range []struct {
		problem string
		updates int
	}{{"", 0}, {"", 0}, {"the CA expired", 1}} {
		client.ClearActions()
		if err := store.Publish(t.Context(), issuer.Status, map[string]string{"problem": step.problem}); err != nil {
			t.Fatal(err)
		}
		updates := 0
		for _, action := range client.Actions() {
			if action.GetVerb() == "update" {
				updates++
			}
		}
		if updates != step.updates {
			t.Errorf("problem %q: %d updates, want %d", step.problem, updates, step.updates)
		}
		status, err := client.CoreV1().ConfigMaps("system").Get(t.Context(), issuer.Status, metav1.GetOptions{})
		if err != nil || status.Data["problem"] != step.problem {
			t.Fatalf("status %v, %v; want problem %q", status.Data, err, step.problem)
		}
	}
}
