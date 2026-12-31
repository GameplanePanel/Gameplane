package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

func testStorageClass(name string, isDefault bool, created time.Time) *storagev1.StorageClass {
	class := &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, CreationTimestamp: metav1.NewTime(created),
			Annotations: map[string]string{"example.com/note": "secret-note"},
		},
		Provisioner: "csi.example.com",
		Parameters:  map[string]string{"pool": "secret-pool"},
	}
	if isDefault {
		class.Annotations["storageclass.kubernetes.io/is-default-class"] = "true"
	}
	return class
}

// storageClassRouter mounts the route behind the real rules for a user with
// the given permissions, or for an admin when there are none.
func storageClassRouter(t *testing.T, reg *kube.Registry, installDefault string, perms ...string) http.Handler {
	t.Helper()
	store := newTestStore(t)
	role := "admin"
	if len(perms) > 0 {
		role = "storage-tester"
		seedRole(t, store, role, perms...)
	}
	rt := &access.Runtime{Registry: reg, Store: store}
	r := chi.NewRouter()
	r.Use(testRuntimeSession(rt, workloadTestActor(t, store, "sam", role)))
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountStorageClasses(r, reg, installDefault)
	return r
}

func addStorageClasses(t *testing.T, reg *kube.Registry, cluster string, classes ...*storagev1.StorageClass) {
	t.Helper()
	k, ok := reg.Get(cluster)
	if !ok {
		t.Fatalf("no cluster %q", cluster)
	}
	for _, class := range classes {
		if _, err := k.Typed.StorageV1().StorageClasses().Create(t.Context(), class, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

func getStorageClasses(t *testing.T, h http.Handler, target string) (storageClassList, string) {
	t.Helper()
	rr := podsGet(t, h, target)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s: code=%d body=%s", target, rr.Code, rr.Body.String())
	}
	var got storageClassList
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got, rr.Body.String()
}

func TestStorageClasses_ListsNamesWithoutDetails(t *testing.T) {
	reg := bindingTestRegistry()
	now := time.Now()
	addStorageClasses(t, reg, "local", testStorageClass("ssd", true, now), testStorageClass("hdd", false, now))
	got, body := getStorageClasses(t, storageClassRouter(t, reg, "", "servers:write"), "/storage-classes?namespace=gameplane-games")

	want := storageClassList{
		Available: true, DefaultName: "ssd", DefaultSource: "cluster",
		Items: []storageClassChoice{
			{Name: "hdd", Provisioner: "csi.example.com"},
			{Name: "ssd", Provisioner: "csi.example.com", ClusterDefault: true},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if strings.Contains(body, "secret-") {
		t.Fatalf("answer carries parameters or annotations: %s", body)
	}
}

func TestStorageClasses_Default(t *testing.T) {
	now := time.Now()
	old, newer := testStorageClass("a-old", true, now.Add(-time.Hour)), testStorageClass("b-new", true, now)
	for _, tc := range []struct {
		name, cluster, install string
		classes                []*storagev1.StorageClass
		wantName, wantSource   string
	}{
		{"the install value wins", "local", "from-helm", []*storagev1.StorageClass{old}, "from-helm", "install"},
		{"the newest of two cluster defaults", "local", "", []*storagev1.StorageClass{old, newer}, "b-new", "cluster"},
		{"no default at all", "local", "", []*storagev1.StorageClass{testStorageClass("hdd", false, now)}, "", "none"},
		{"a registered cluster has its own install value", "remote", "from-helm", []*storagev1.StorageClass{newer}, "", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := bindingTestRegistry()
			addStorageClasses(t, reg, tc.cluster, tc.classes...)
			got, _ := getStorageClasses(t, storageClassRouter(t, reg, tc.install), "/storage-classes?cluster="+tc.cluster)
			if got.DefaultName != tc.wantName || got.DefaultSource != tc.wantSource {
				t.Fatalf("default = %q from %q, want %q from %q", got.DefaultName, got.DefaultSource, tc.wantName, tc.wantSource)
			}
			if len(got.Items) != len(tc.classes) {
				t.Fatalf("items = %+v, want the %d classes of %s", got.Items, len(tc.classes), tc.cluster)
			}
		})
	}
}

func TestStorageClasses_UnreadableListIsNotAnError(t *testing.T) {
	for name, failure := range map[string]error{
		"forbidden": apierrors.NewForbidden(schema.GroupResource{Group: "storage.k8s.io", Resource: "storageclasses"}, "", nil),
		"timed out": context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			reg := bindingTestRegistry()
			k, _ := reg.Get("local")
			k.Typed.(*kubefake.Clientset).PrependReactor("list", "storageclasses", func(clienttesting.Action) (bool, runtime.Object, error) {
				return true, nil, failure
			})
			got, body := getStorageClasses(t, storageClassRouter(t, reg, ""), "/storage-classes")
			if got.Available || got.Items == nil || len(got.Items) != 0 || got.DefaultSource != "unknown" {
				t.Fatalf("got %s", body)
			}
			got, _ = getStorageClasses(t, storageClassRouter(t, reg, "from-helm"), "/storage-classes")
			if got.Available || got.DefaultName != "from-helm" {
				t.Fatalf("the install default is known without the list, got %+v", got)
			}
		})
	}
}

func TestStorageClasses_NeedsServersWrite(t *testing.T) {
	reg := bindingTestRegistry()
	h := storageClassRouter(t, reg, "", "servers:read", "servers:create")
	if rr := podsGet(t, h, "/storage-classes"); rr.Code != http.StatusForbidden {
		t.Fatalf("code=%d body=%s, want 403", rr.Code, rr.Body.String())
	}
}
