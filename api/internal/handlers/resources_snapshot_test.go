package handlers

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func snapshotSourceServer(name string) *unstructured.Unstructured {
	server := newServerObj("gameplane-games", name)
	server.Object["spec"].(map[string]any)["storage"] = map[string]any{
		"dataSource": map[string]any{"kind": "VolumeSnapshot", "name": "saved-world"},
	}
	return server
}

func snapshotSourceObjects() (*unstructured.Unstructured, *unstructured.Unstructured) {
	backup := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "Backup",
		"metadata": map[string]any{"namespace": "gameplane-games", "name": "world-backup", "uid": "backup-original"},
		"spec":     map[string]any{"strategy": "volume-snapshot"},
		"status":   map[string]any{"phase": "Succeeded", "snapshotID": "saved-world"},
	}}
	snapshot := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot",
		"metadata": map[string]any{"namespace": "gameplane-games", "name": "saved-world", "uid": "snapshot-original"},
		"status":   map[string]any{"readyToUse": true},
	}}
	controller := true
	snapshot.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "gameplane.local/v1alpha1", Kind: "Backup", Name: backup.GetName(), UID: backup.GetUID(), Controller: &controller,
	}})
	return snapshot, backup
}

func snapshotServerClient(snapshot, backup *unstructured.Unstructured, servers ...runtime.Object) *kube.Client {
	source := fleetObject("GameServer", scope.DefaultNamespace, "source", "source-uid")
	annotations := backup.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[kube.RecoveryServerUID] = string(source.GetUID())
	backup.SetAnnotations(annotations)
	_ = unstructured.SetNestedField(backup.Object, source.GetName(), "spec", "serverRef", "name")
	return fakeKubeClient(append([]runtime.Object{snapshot, backup, source, redactTemplate()}, servers...)...)
}

func snapshotSourceUser(cluster, namespace string, permissions ...string) *auth.User {
	grants := make(map[string]struct{}, len(permissions))
	for _, permission := range permissions {
		grants[permission] = struct{}{}
	}
	u := &auth.User{ID: 2, Username: "restorer", Role: assignedServersOnly,
		Perms: map[string]map[string]map[string]struct{}{cluster: {namespace: grants}}}
	// Isolate the scoped writes under test from the required read duties.
	for _, cl := range []string{cluster, scope.DefaultCluster} {
		if u.Perms[cl] == nil {
			u.Perms[cl] = map[string]map[string]struct{}{}
		}
		u.Perms[cl]["*"] = map[string]struct{}{"servers:read": {}, "templates:read": {}, "backups:read": {}}
	}
	return u
}

func snapshotRoutes(t *testing.T, k *kube.Client, cluster string, user *auth.User) (http.Handler, *kube.Registry) {
	t.Helper()
	rt := fakeWorkloadRuntime(t, k, cluster)
	if user != nil {
		seedFleetActor(t, rt, user)
	}
	return authenticatedWorkloadRoutes(rt, user), rt.Registry
}

func TestResources_SnapshotSourceRequiresBothScopedPermissions(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		for _, tc := range []struct {
			name    string
			user    *auth.User
			allowed bool
		}{
			{"writer", snapshotSourceUser("local", "gameplane-games", "servers:write"), false},
			{"restorer", snapshotSourceUser("local", "gameplane-games", "backups:restore"), false},
			{"both", snapshotSourceUser("local", "gameplane-games", "servers:write", "backups:restore"), true},
			{"other namespace", snapshotSourceUser("local", "other", "servers:write", "backups:restore"), false},
			{"other cluster", snapshotSourceUser("remote", "gameplane-games", "servers:write", "backups:restore"), false},
			{"no session", nil, false},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				snapshot, backup := snapshotSourceObjects()
				k := snapshotServerClient(snapshot, backup)
				desired := snapshotSourceServer("alpha")
				path, want := "/servers/", http.StatusCreated
				if method == http.MethodPut {
					k = snapshotServerClient(snapshot, backup, newServerObj("gameplane-games", "alpha"))
					desired.SetResourceVersion("1")
					path, want = "/servers/alpha", http.StatusOK
				}
				if !tc.allowed {
					want = http.StatusForbidden
				}
				if tc.user == nil {
					want = http.StatusUnauthorized
				}
				router, _ := snapshotRoutes(t, k, scope.DefaultCluster, tc.user)
				rr := do(t, router, method, path, desired)
				if rr.Code != want {
					t.Fatalf("got %d %s, want %d", rr.Code, rr.Body, want)
				}
			})
		}
	}
}

func TestResources_SnapshotSourceRejectsUntrustedProvenance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*unstructured.Unstructured, *unstructured.Unstructured)
	}{
		{"orphan", func(s, _ *unstructured.Unstructured) { s.SetOwnerReferences(nil) }},
		{"missing snapshot UID", func(s, _ *unstructured.Unstructured) { s.SetUID("") }},
		{"conflicting owner", func(s, _ *unstructured.Unstructured) {
			s.SetOwnerReferences(append(s.GetOwnerReferences(), metav1.OwnerReference{Kind: "Backup", UID: "wrong"}))
		}},
		{"snapshot replaced", func(_, b *unstructured.Unstructured) {
			b.SetAnnotations(map[string]string{"backup.gameplane.local/snapshot-identity": `{"uid":"different"}`})
		}},
		{"malformed snapshot identity", func(_, b *unstructured.Unstructured) {
			b.SetAnnotations(map[string]string{"backup.gameplane.local/snapshot-identity": `{"uid":""}`})
		}},
		{"replaced backup", func(_, b *unstructured.Unstructured) { b.SetUID(types.UID("replacement")) }},
		{"empty owner UID", func(s, _ *unstructured.Unstructured) {
			refs := s.GetOwnerReferences()
			refs[0].UID = ""
			s.SetOwnerReferences(refs)
		}},
		{"foreign group", func(s, _ *unstructured.Unstructured) {
			refs := s.GetOwnerReferences()
			refs[0].APIVersion = "foreign.local/v1alpha1"
			s.SetOwnerReferences(refs)
		}},
		{"noncontroller owner", func(s, _ *unstructured.Unstructured) {
			refs := s.GetOwnerReferences()
			refs[0].Controller = nil
			s.SetOwnerReferences(refs)
		}},
		{"other namespace", func(_, b *unstructured.Unstructured) { b.SetNamespace("other") }},
		{"deleted backup", func(_, b *unstructured.Unstructured) { now := metav1.Now(); b.SetDeletionTimestamp(&now) }},
		{"deleting snapshot", func(s, _ *unstructured.Unstructured) { now := metav1.Now(); s.SetDeletionTimestamp(&now) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, backup := snapshotSourceObjects()
			tc.change(snapshot, backup)
			rr := do(t, adminWorkloadRoutes(t, snapshotServerClient(snapshot, backup)), http.MethodPost, "/servers/", snapshotSourceServer("alpha"))
			if rr.Code != http.StatusForbidden {
				t.Fatalf("got %d %s, want 403", rr.Code, rr.Body)
			}
		})
	}
}

func TestResources_SnapshotSourceUnchangedDoesNotRequireRestore(t *testing.T) {
	live := snapshotSourceServer("alpha")
	testObjectIdentity(live)
	desired := live.DeepCopy()
	desired.Object["spec"].(map[string]any)["suspend"] = true
	// The source may have expired after provisioning; ordinary server updates
	// must not require it to remain available.
	router, _, writer := serverPermissionRoutes(t, fakeKubeClient(live, redactTemplate()))
	rr := doWithUser(t, router, http.MethodPut, "/servers/alpha", desired, writer)
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s, want 200", rr.Code, rr.Body)
	}
	unstructured.RemoveNestedField(desired.Object, "spec", "storage", "dataSource", "kind")
	rr = doWithUser(t, router, http.MethodPut, "/servers/alpha", desired, writer)
	if rr.Code != http.StatusOK {
		t.Fatalf("same selection with default kind rechecked: %d %s", rr.Code, rr.Body)
	}
}

func TestResources_SnapshotSourceRejectsUnfinishedOrAbortedCapture(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*unstructured.Unstructured, *unstructured.Unstructured)
	}{
		{"pending", func(_, b *unstructured.Unstructured) { b.Object["status"] = map[string]any{"phase": "Pending"} }},
		{"running", func(_, b *unstructured.Unstructured) {
			b.Object["status"] = map[string]any{"phase": "Running", "snapshotID": "saved-world"}
		}},
		{"failed with late ready", func(_, b *unstructured.Unstructured) {
			b.Object["status"] = map[string]any{"phase": "Failed", "snapshotID": "saved-world"}
		}},
		{"wrong snapshot", func(_, b *unstructured.Unstructured) {
			b.Object["status"] = map[string]any{"phase": "Succeeded", "snapshotID": "another-capture"}
		}},
		{"wrong strategy", func(_, b *unstructured.Unstructured) {
			b.Object["spec"] = map[string]any{"strategy": "restic-snapshot"}
		}},
		{"wrong bound content", func(s, b *unstructured.Unstructured) {
			_ = unstructured.SetNestedField(b.Object, "original", "status", "volumeSnapshotContentName")
			_ = unstructured.SetNestedField(s.Object, "other", "status", "boundVolumeSnapshotContentName")
		}},
		{"not ready", func(s, _ *unstructured.Unstructured) { s.Object["status"] = map[string]any{"readyToUse": false} }},
		{"unknown readiness", func(s, _ *unstructured.Unstructured) { delete(s.Object, "status") }},
		{"backup aborted before status update", func(_, b *unstructured.Unstructured) {
			b.SetAnnotations(map[string]string{"backup.gameplane.local/snapshot-aborted": "true"})
		}},
		{"snapshot aborted", func(s, _ *unstructured.Unstructured) {
			s.SetAnnotations(map[string]string{"backup.gameplane.local/snapshot-aborted": "true"})
		}},
		{"copy aborted", func(_, b *unstructured.Unstructured) {
			b.SetAnnotations(map[string]string{"backup.gameplane.local/copy-aborted": "cancelled"})
		}},
	} {
		for _, method := range []string{http.MethodPost, http.MethodPut, "clone"} {
			t.Run(tc.name+"/"+method, func(t *testing.T) {
				snapshot, backup := snapshotSourceObjects()
				tc.change(snapshot, backup)
				k := snapshotServerClient(snapshot, backup)
				path, verb := "/servers/", method
				desired := snapshotSourceServer("alpha")
				var body any = desired
				switch method {
				case http.MethodPut:
					k = snapshotServerClient(snapshot, backup, newServerObj(scope.DefaultNamespace, "alpha"))
					desired.SetResourceVersion("1")
					path = "/servers/alpha"
				case "clone":
					k = snapshotServerClient(snapshot, backup, desired)
					path, verb = "/servers/alpha:clone", http.MethodPost
					body = map[string]any{"newName": "beta"}
				}
				rr := do(t, adminWorkloadRoutes(t, k), verb, path, body)
				if rr.Code != http.StatusForbidden {
					t.Fatalf("got %d %s, want 403", rr.Code, rr.Body)
				}
			})
		}
	}
}

func TestResources_SnapshotSourceDefaultsKind(t *testing.T) {
	snapshot, backup := snapshotSourceObjects()
	desired := snapshotSourceServer("alpha")
	unstructured.RemoveNestedField(desired.Object, "spec", "storage", "dataSource", "kind")
	rr := do(t, adminWorkloadRoutes(t, snapshotServerClient(snapshot, backup)), http.MethodPost, "/servers/", desired)
	if rr.Code != http.StatusCreated {
		t.Fatalf("got %d %s, want 201", rr.Code, rr.Body)
	}
}

func TestResources_SnapshotSourceRemovalRequiresRestore(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		live := snapshotSourceServer("alpha")
		testObjectIdentity(live)
		desired := live.DeepCopy()
		unstructured.RemoveNestedField(desired.Object, "spec", "storage", "dataSource")
		user := snapshotSourceUser("local", "gameplane-games", "servers:write")
		want := http.StatusForbidden
		if allowed {
			user = snapshotSourceUser("local", "gameplane-games", "servers:write", "backups:restore")
			want = http.StatusOK
		}
		router, _ := snapshotRoutes(t, fakeKubeClient(live, redactTemplate()), scope.DefaultCluster, user)
		rr := do(t, router, http.MethodPut, "/servers/alpha", desired)
		if rr.Code != want {
			t.Fatalf("allowed=%t: got %d %s, want %d", allowed, rr.Code, rr.Body, want)
		}
	}
}

func TestResources_SnapshotSourceUsesSelectedCluster(t *testing.T) {
	snapshot, backup := snapshotSourceObjects()
	user := snapshotSourceUser("remote", "gameplane-games", "servers:write", "backups:restore")
	router, reg := snapshotRoutes(t, snapshotServerClient(snapshot, backup), "remote", user)
	rr := do(t, router, http.MethodPost, "/servers/?cluster=remote", snapshotSourceServer("alpha"))
	if rr.Code != http.StatusCreated {
		t.Fatalf("remote source: got %d %s, want 201", rr.Code, rr.Body)
	}
	local, _ := reg.Get("local")
	if _, err := local.GetServer(t.Context(), "gameplane-games", "alpha"); err == nil {
		t.Fatal("remote create wrote to local cluster")
	}
}

func TestResources_SnapshotSourceReadFailureFailsClosed(t *testing.T) {
	for _, resource := range []string{"volumesnapshots", "backups"} {
		t.Run(resource, func(t *testing.T) {
			snapshot, backup := snapshotSourceObjects()
			k := snapshotServerClient(snapshot, backup)
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", resource, func(ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("private-cluster-address: connection failed")
			})
			rr := do(t, adminWorkloadRoutes(t, k), http.MethodPost, "/servers/", snapshotSourceServer("alpha"))
			if rr.Code != http.StatusServiceUnavailable || strings.Contains(rr.Body.String(), "private-cluster-address") {
				t.Fatalf("got %d %s, want generic 503", rr.Code, rr.Body)
			}
			if _, err := k.GetServer(t.Context(), "gameplane-games", "alpha"); err == nil {
				t.Fatal("created server despite unverifiable snapshot")
			}
		})
	}
}

func TestLifecycle_CloneSnapshotReadFailureIsGeneric(t *testing.T) {
	for _, resource := range []string{"volumesnapshots", "backups"} {
		t.Run(resource, func(t *testing.T) {
			snapshot, backup := snapshotSourceObjects()
			k := snapshotServerClient(snapshot, backup, snapshotSourceServer("alpha"))
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", resource, func(ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("private-cluster-address: connection failed")
			})
			rr := do(t, adminWorkloadRoutes(t, k), http.MethodPost, "/servers/alpha:clone", map[string]any{"newName": "beta"})
			if rr.Code != http.StatusServiceUnavailable || strings.Contains(rr.Body.String(), "private-cluster-address") {
				t.Fatalf("got %d %s, want generic 503", rr.Code, rr.Body)
			}
			if _, err := k.GetServer(t.Context(), "gameplane-games", "beta"); err == nil {
				t.Fatal("cloned server despite unverifiable snapshot")
			}
		})
	}
}

func TestResources_SnapshotSourceNormalizesClusterSelector(t *testing.T) {
	for _, selector := range []string{"%20", "%20local%20"} {
		for _, method := range []string{http.MethodPost, http.MethodPut, "clone"} {
			t.Run(method+"/"+selector, func(t *testing.T) {
				snapshot, backup := snapshotSourceObjects()
				k := snapshotServerClient(snapshot, backup)
				path, want := "/servers/", http.StatusCreated
				desired := snapshotSourceServer("alpha")
				var body any = desired
				verb := method
				switch method {
				case http.MethodPut:
					k = snapshotServerClient(snapshot, backup, newServerObj(scope.DefaultNamespace, "alpha"))
					desired.SetResourceVersion("1")
					path, want = "/servers/alpha", http.StatusOK
				case "clone":
					k = snapshotServerClient(snapshot, backup, desired)
					path, want, verb = "/servers/alpha:clone", http.StatusOK, http.MethodPost
					body = map[string]any{"newName": "beta"}
				}
				user := snapshotSourceUser("local", "gameplane-games", "servers:write", "backups:restore")
				router, _ := snapshotRoutes(t, k, scope.DefaultCluster, user)
				rr := do(t, router, verb, path+"?cluster="+selector, body)
				if rr.Code != want {
					t.Fatalf("got %d %s, want %d", rr.Code, rr.Body, want)
				}
			})
		}
	}
}
