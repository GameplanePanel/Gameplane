package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func TestBackupDestinationNameFirstByName(t *testing.T) {
	rt, actor, k, gs := contentTestPlacement(t)
	ctx := access.WithRuntime(auth.WithUser(t.Context(), actor), rt)
	b, err := rt.RecoveryBinding(ctx, actor.ID, "local", gs.GetNamespace(), gs.GetName(), string(gs.GetUID()))
	if err != nil {
		t.Fatal(err)
	}
	target := &modTarget{k: k, server: gs, namespace: gs.GetNamespace()}
	req := httptest.NewRequestWithContext(access.WithBinding(ctx, b), http.MethodGet, "/", nil)
	view := func() modpackView { return (&registryHandler{}).modpackViewFor(req, target, gs, true) }
	// An unlabelled repository or an incomplete labelled Secret cannot win.
	unlabelled := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "aaa", UID: "unlabelled", Namespace: gs.GetNamespace()},
		Data: map[string][]byte{"repo": []byte("s3:bucket/test"), "password": []byte("unused")}}
	if _, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Create(ctx, unlabelled, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := view(); got.BackupAvailable || got.BackupDestination != "" {
		t.Fatalf("no usable recipient: %+v", got)
	}
	prepareRepository(t, k, "other")
	prepareRepository(t, k, "approved")
	if got := view(); !got.BackupAvailable || got.BackupDestination != "approved" || got.BackupDestinationUID != "uid-approved" {
		t.Fatalf("want first complete labelled destination with UID, got %+v", got)
	}
}

func TestBackupDestinationNameNone(t *testing.T) {
	_, _, k, gs := contentTestPlacement(t)
	prepareRepository(t, k, "approved")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	for _, target := range []*modTarget{{k: k, namespace: gs.GetNamespace()}, {namespace: gs.GetNamespace()}} {
		view := (&registryHandler{}).modpackViewFor(req, target, gs, true)
		if view.BackupDestination != "" || view.BackupDestinationUID != "" || view.BackupAvailable {
			t.Fatalf("unbound view exposed backup choices: %+v", view)
		}
	}
}
