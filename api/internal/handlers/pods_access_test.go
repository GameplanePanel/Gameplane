package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestNamespacePodAndEventReadsRespectServerBlocks(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	ns := scope.DefaultNamespace
	k := reg.Default()
	reader := &auth.User{ID: seedUser(t, store, "pod-reader", "viewer", "")}
	bindAccountActor(t, store, reader, "viewer")
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), reader)))
		})
	})
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, rbac.NewFileAccess(reg, reg)))
	MountPods(r, reg, podsControlPlaneNS)
	MountPodEvents(r, reg)
	control := true
	for _, name := range []string{"visible", "hidden"} {
		server := fleetObject("GameServer", ns, name, "uid-"+name)
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("sts-" + name),
			OwnerReferences: []metav1.OwnerReference{{Name: name, APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", UID: server.GetUID(), Controller: &control}}}}
		if _, err := k.Typed.AppsV1().StatefulSets(ns).Create(ctx, sts, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		pod := podsObj(ns, name+"-0", map[string]string{serverInstanceLabel: name})
		pod.UID = types.UID("pod-" + name)
		pod.OwnerReferences = []metav1.OwnerReference{{Name: name, APIVersion: "apps/v1", Kind: "StatefulSet", UID: sts.UID, Controller: &control}}
		pod.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "SECRET", Value: "private-" + name}}
		if _, err := k.Typed.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		event := &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: name + "-event", Namespace: ns},
			InvolvedObject: corev1.ObjectReference{Namespace: ns, Kind: "Pod", Name: pod.Name, UID: pod.UID}, Message: "event-" + name}
		if _, err := k.Typed.CoreV1().Events(ns).Create(ctx, event, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if name == "visible" {
			mixed := event.DeepCopy()
			mixed.Name = "visible-related"
			mixed.Message = "also affects hidden"
			mixed.Related = &corev1.ObjectReference{Namespace: ns, Kind: "Pod", Name: "hidden-0", UID: "pod-hidden"}
			if _, err := k.Typed.CoreV1().Events(ns).Create(ctx, mixed, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES ('hide',?,'local','local-generation',?,?,'hidden','uid-hidden','server.view','[]')`, reader.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	query := "?namespace=" + ns
	list := podsGet(t, r, "/pods"+query)
	if names := podsDecodeList(t, list); len(names) != 1 || names[0] != "visible-0" || strings.Contains(list.Body.String(), "private-") {
		t.Fatalf("namespace pods leaked a hidden server or environment: %s", list.Body)
	}
	if rr := podsGet(t, r, "/pods/hidden-0"+query); rr.Code != http.StatusNotFound {
		t.Fatalf("hidden pod: %d %s", rr.Code, rr.Body)
	}
	if rr := podsGet(t, r, "/servers/visible/events"+query); rr.Code != http.StatusOK ||
		!strings.Contains(rr.Body.String(), "event-visible") || strings.Contains(rr.Body.String(), "hidden") {
		t.Fatalf("server event included a related hidden workload or lost its own event: %d %s", rr.Code, rr.Body)
	}
	if rr := podsGet(t, r, "/pods/visible-0"+query); rr.Code != 200 || strings.Contains(rr.Body.String(), "private-") {
		t.Fatalf("visible pod: %d %s", rr.Code, rr.Body)
	}
	events := podsGet(t, r, "/kube-events"+query)
	var result kubeEventList
	if err := json.Unmarshal(events.Body.Bytes(), &result); err != nil || events.Code != 200 || result.Total != 1 || len(result.Items) != 1 || result.Items[0].Message != "event-visible" {
		t.Fatalf("filtered events: %d %s", events.Code, events.Body)
	}
	bindAccountActor(t, store, reader, "admin")
	if rr := podsGet(t, r, "/pods/hidden-0"+query); rr.Code != http.StatusNotFound {
		t.Fatalf("primary administrator bypassed the server Block: %d %s", rr.Code, rr.Body)
	}
}
