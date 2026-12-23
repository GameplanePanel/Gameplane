package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// drainTemplateQueue returns the template names queued so far, in order.
func drainTemplateQueue(q workqueue.TypedRateLimitingInterface[reconcile.Request]) []string {
	var names []string
	for q.Len() > 0 {
		req, _ := q.Get()
		q.Done(req)
		names = append(names, req.Name)
	}
	return names
}

func TestEnqueueTemplateForServerOnlyWhenCountCanChange(t *testing.T) {
	h := enqueueTemplateForServer()
	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	defer q.ShutDown()
	server := func(template string) *gameplanev1alpha1.GameServer {
		return &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "server", Namespace: "games"},
			Spec: gameplanev1alpha1.GameServerSpec{TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: template}}}
	}
	want := func(step string, names ...string) {
		t.Helper()
		got := drainTemplateQueue(q)
		if len(got) != len(names) {
			t.Fatalf("%s queued %v, want %v", step, got, names)
		}
		for i := range names {
			if got[i] != names[i] {
				t.Fatalf("%s queued %v, want %v", step, got, names)
			}
		}
	}

	h.Create(t.Context(), event.CreateEvent{Object: server("minecraft")}, q)
	want("create", "minecraft")

	heartbeat := server("minecraft")
	heartbeat.Status.Phase = "Running"
	heartbeat.ResourceVersion = "2"
	h.Update(t.Context(), event.UpdateEvent{ObjectOld: server("minecraft"), ObjectNew: heartbeat}, q)
	want("status update")

	h.Update(t.Context(), event.UpdateEvent{ObjectOld: server("minecraft"), ObjectNew: server("valheim")}, q)
	want("template change", "minecraft", "valheim")

	h.Delete(t.Context(), event.DeleteEvent{Object: server("valheim")}, q)
	want("delete", "valheim")

	h.Create(t.Context(), event.CreateEvent{Object: server("")}, q)
	want("server without a template")
}
