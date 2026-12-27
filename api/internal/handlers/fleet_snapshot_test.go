package handlers

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestFleetSnapshotFailureRetainsOnlyVerifiedProjections(t *testing.T) {
	home := fleetTestClient(catalogWithoutPasswords())
	tmpl := redactTemplate()
	servers := make([]unstructured.Unstructured, fleetPageSize+1)
	var blocked string
	for i := range servers {
		name := fmt.Sprintf("server-%03d", i)
		gs := serverWithConfig(name, plainConfig())
		gs.SetUID(types.UID("uid-" + name))
		gs.SetAnnotations(nil)
		cm := pinRedactionTemplate(t, home, gs, tmpl)
		if i == fleetPageSize {
			blocked = cm.Name
		}
		servers[i] = *gs
	}
	home.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
		opts := a.(interface{ GetListOptions() metav1.ListOptions }).GetListOptions()
		result := &unstructured.UnstructuredList{}
		switch opts.Continue {
		case "":
			result.Items = servers[:fleetPageSize]
			result.SetContinue("last")
		case "last":
			result.Items = servers[fleetPageSize:]
		default:
			return true, nil, fmt.Errorf("unexpected cursor %q", opts.Continue)
		}
		return true, result.DeepCopy(), nil
	})
	client := home.Typed.(*kubefake.Clientset)
	client.PrependReactor("get", "configmaps", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if a.(clienttesting.GetAction).GetName() == blocked {
			return true, nil, context.DeadlineExceeded
		}
		return false, nil, nil
	})
	reg := clusterTestRegistry(home)
	admin := &auth.User{ID: 42, Role: "admin"}
	router := fleetRouter(t, reg, admin, &auth.User{ID: 83})
	got := decodeFleet[fleetResource](t, router, admin, pagedServerURL)
	if !got.Partial || len(got.Issues) != 1 || got.Issues[0].Code != "unavailable" || len(got.Items) != len(servers) {
		t.Fatalf("snapshot failure lost verified rows or issue: rows=%d issues=%+v", len(got.Items), got.Issues)
	}
	for i, item := range got.Items {
		cfg := specConfig(t, item.Resource.Object)
		want := "hello"
		if i == fleetPageSize {
			want = configRedactedMarker
		}
		if item.Target.UID != string(servers[i].GetUID()) || cfg["MOTD"] != want ||
			cfg["RCON_PASSWORD"] != configRedactedMarker || cfg["ADMIN_PASSWORD"] != configRedactedMarker {
			t.Fatalf("row %d crossed a snapshot or returned unverified fields", i)
		}
	}
	reads := 0
	for _, a := range client.Actions() {
		if a.Matches("list", "configmaps") {
			t.Fatal("fleet needs only GET on the server's own snapshots")
		}
		if a.Matches("get", "configmaps") && strings.HasPrefix(a.(clienttesting.GetAction).GetName(), "gpt-") {
			reads++
		}
	}
	if reads != len(servers) {
		t.Fatalf("%d snapshot GETs for %d UIDs", reads, len(servers))
	}

	hidden := decodeFleet[fleetResource](t, router, &auth.User{ID: 83}, pagedServerURL)
	if hidden.Partial || len(hidden.Scopes)+len(hidden.Items)+len(hidden.Issues) != 0 {
		t.Fatal("snapshot failure disclosed a hidden scope")
	}
	// A later successful request must resolve the same UID from scratch.
	blocked = ""
	retry := decodeFleet[fleetResource](t, router, admin, pagedServerURL)
	if retry.Partial || len(retry.Items) != len(servers) || specConfig(t, retry.Items[fleetPageSize].Resource.Object)["MOTD"] != "hello" {
		t.Fatal("partial result or missing snapshot persisted across requests")
	}
}
