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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func seedPodWorkload(t *testing.T, k *kube.Client, pod *corev1.Pod) {
	t.Helper()
	ctx, ns := t.Context(), pod.Namespace
	name := strings.TrimSuffix(pod.Name, "-0")
	control := true
	server := fleetObject("GameServer", ns, name, "uid-"+name)
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("sts-" + name),
		OwnerReferences: []metav1.OwnerReference{{Name: name, APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", UID: server.GetUID(), Controller: &control}}}}
	if _, err := k.Typed.AppsV1().StatefulSets(ns).Create(ctx, sts, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod.UID = types.UID("pod-" + name)
	pod.OwnerReferences = []metav1.OwnerReference{{Name: name, APIVersion: "apps/v1", Kind: "StatefulSet", UID: sts.UID, Controller: &control}}
}

func podVisibilityFixture(t *testing.T, controlNS string) (http.Handler, *db.Store, *kube.Registry, *auth.User) {
	t.Helper()
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	ns := scope.DefaultNamespace
	k := reg.Default()
	reader := workloadTestActor(t, store, "pod-reader", "viewer")
	r := chi.NewRouter()
	r.Use(testRuntimeSession(&access.Runtime{Registry: reg, Store: store}, reader))
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, rbac.NewFileAccess(reg, reg)))
	MountPods(r, reg, controlNS)
	MountPodEvents(r, reg)
	for _, name := range []string{"visible", "hidden"} {
		pod := podsObj(ns, name+"-0", map[string]string{serverInstanceLabel: name})
		seedPodWorkload(t, k, pod)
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
	return r, store, reg, reader
}

func TestNamespacePodAndEventReadsRespectServerBlocks(t *testing.T) {
	r, store, _, reader := podVisibilityFixture(t, podsControlPlaneNS)
	query := "?namespace=" + scope.DefaultNamespace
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

func TestPodCollectionsNeverUseControlPlaneProjectionForGameNamespace(t *testing.T) {
	r, store, _, reader := podVisibilityFixture(t, scope.DefaultNamespace)
	bindAccountActor(t, store, reader, "admin")
	for _, path := range []string{"/pods", "/kube-events"} {
		rr := podsGet(t, r, path+"?namespace="+scope.DefaultNamespace)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "visible-0") ||
			strings.Contains(rr.Body.String(), "hidden") || strings.Contains(rr.Body.String(), "private-") {
			t.Fatalf("%s exposed unfiltered system view: %d %s", path, rr.Code, rr.Body)
		}
	}
}

func TestPodEventsRequireTheWholeWorkloadChain(t *testing.T) {
	for _, level := range []string{"pod", "statefulset"} {
		for _, change := range []string{"owner API", "owner name", "deleting", "second owner"} {
			t.Run(level+"/"+change, func(t *testing.T) {
				r, _, reg, _ := podVisibilityFixture(t, podsControlPlaneNS)
				client := reg.Default().Typed.(*kubefake.Clientset)
				client.PrependReactor("get", level+"s", func(action clienttesting.Action) (bool, runtime.Object, error) {
					key := action.(clienttesting.GetAction).GetName()
					obj, err := client.Tracker().Get(action.GetResource(), action.GetNamespace(), key)
					if err != nil {
						return true, nil, err
					}
					meta := obj.(metav1.Object)
					refs := meta.GetOwnerReferences()
					switch change {
					case "owner API":
						refs[0].APIVersion = "elsewhere.example/v1"
					case "owner name":
						refs[0].Name = "hidden"
					case "deleting":
						now := metav1.Now()
						meta.SetDeletionTimestamp(&now)
					case "second owner":
						refs = append(refs, metav1.OwnerReference{Name: "hidden", UID: "uid-hidden", Kind: "GameServer", APIVersion: "gameplane.local/v1alpha1"})
					}
					meta.SetOwnerReferences(refs)
					return true, obj, nil
				})
				for _, path := range []string{"/servers/visible/events", "/kube-events", "/servers/visible/pods"} {
					rr := podsGet(t, r, path)
					if rr.Code != 200 || strings.Contains(rr.Body.String(), "event-visible") || strings.Contains(rr.Body.String(), "visible-0") {
						t.Fatalf("unverified child on %s: %d %s", path, rr.Code, rr.Body)
					}
				}
			})
		}
	}
}

func TestServerPodReadsRecheckAfterKubernetes(t *testing.T) {
	for _, tc := range []struct {
		path, verb, resource string
		at                   int
	}{
		{"/servers/visible/events", "list", "events", 1},
		{"/servers/visible/pods", "get", "pods", 1},
		{"/servers/visible/logs/pod/tail?pod=visible-0", "get", "pods", 2},
		{"/pods", "get", "pods", 1},
		{"/kube-events", "get", "pods", 1},
		{"/pods/visible-0", "get", "pods", 2},
	} {
		t.Run(tc.path, func(t *testing.T) {
			r, store, reg, actor := podVisibilityFixture(t, podsControlPlaneNS)
			if before := podsGet(t, r, tc.path); before.Code != 200 || !containsPodData(before.Body.String()) {
				t.Fatalf("authorized read %d %s", before.Code, before.Body)
			}
			calls := 0
			reg.Default().Typed.(*kubefake.Clientset).PrependReactor(tc.verb, tc.resource, func(clienttesting.Action) (bool, runtime.Object, error) {
				calls++
				if calls == tc.at {
					if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", actor.ID); err != nil {
						t.Fatal(err)
					}
				}
				return false, nil, nil
			})
			rr := podsGet(t, r, tc.path)
			if calls < tc.at || rr.Code != http.StatusNotFound && rr.Code != http.StatusForbidden || containsPodData(rr.Body.String()) {
				t.Fatalf("after session invalidation (%d reads) %d %s", calls, rr.Code, rr.Body)
			}
		})
	}
}

func containsPodData(body string) bool {
	return strings.Contains(body, "visible-0") || strings.Contains(body, "event-visible") || strings.Contains(body, "fake logs")
}

func TestPodTailDropsSetupOnBaselineChange(t *testing.T) {
	r, store, reg, actor := podVisibilityFixture(t, podsControlPlaneNS)
	const tail = "/servers/visible/logs/pod/tail?pod=visible-0&previous=true"
	const setup = tail + "&container=setup"
	reads := 0
	reg.Default().Typed.(*kubefake.Clientset).PrependReactor("get", "pods/log", func(a clienttesting.Action) (bool, runtime.Object, error) {
		opts := a.(clienttesting.GenericAction).GetValue().(*corev1.PodLogOptions)
		reads++
		if !opts.Previous {
			t.Error("expected previous container logs")
		}
		if reads == 2 {
			if opts.Container != "setup" {
				t.Fatalf("expected setup in flight, got %q", opts.Container)
			}
			// Change only the baseline while Kubernetes is returning setup
			// output. The credential and logs.history must remain usable.
			ns := scope.DefaultNamespace
			if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
VALUES ('narrow',?,'local','local-generation',?,?,'visible','uid-visible','players.count','[]')`, actor.ID, ns, "uid-"+ns); err != nil {
				t.Fatal(err)
			}
		}
		return true, &runtime.Unknown{Raw: []byte("previous-" + opts.Container)}, nil
	})
	if rr := podsGet(t, r, setup); rr.Code != http.StatusOK || rr.Body.String() != "previous-setup" {
		t.Fatalf("baseline setup read failed: %d", rr.Code)
	}
	// The first request loses access in flight. Both retries must stop before GetLogs.
	for _, path := range []string{setup, setup, tail + "&container=init"} {
		rr := podsGet(t, r, path)
		if rr.Code != http.StatusForbidden || strings.Contains(rr.Body.String(), "previous-") || reads != 2 {
			t.Fatalf("setup withdrawal: status %d, log reads %d", rr.Code, reads)
		}
	}
	if rr := podsGet(t, r, tail); rr.Code != http.StatusOK || rr.Body.String() != "previous-game" || reads != 3 {
		t.Fatalf("default tail after withdrawal: status %d, log reads %d", rr.Code, reads)
	}
}
