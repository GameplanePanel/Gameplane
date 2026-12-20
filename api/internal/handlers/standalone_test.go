package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestStandaloneOwnerDispatchReadsRegistrationInTransaction(t *testing.T) {
	store, home, reg, _ := standaloneHandlerStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	registration, err := home.Clusters().Create(ctx, newCluster("remote", nil, nil), metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	server := ownedServerObj("alpha", nil)
	k := fakeKubeClient(server)
	seedWorkloadNamespaces(t, k, "remote")
	reg.SetWithUID("remote", registration.GetUID(), k)
	rt := &access.Runtime{Registry: reg, Store: store}
	router := fleetTestRoutes(t, rt, serverOwnerUser())
	prior, err := rt.Resolve(ctx, "remote", scope.DefaultNamespace, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	recipient := seedUser(t, store, "recipient", "viewer", "recipient-password")
	rr := doWithUserContext(ctx, t, router, http.MethodPost, "/servers/alpha:transfer?cluster=remote", transferReq{UserID: recipient}, serverOwnerUser())
	if rr.Code != http.StatusNoContent {
		t.Fatalf("standalone transfer: %d %s", rr.Code, rr.Body)
	}
	pin := reg.PinWorkloadClient("remote")
	tx, err := store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	live, err := rt.RefreshIn(ctx, tx, pin, prior.Target)
	if err != nil || live.Target.OwnerID != recipient {
		t.Fatalf("owner was not reloaded: %+v %v", live.Target, err)
	}
	// The registry still holds the old client. Deletion in the active
	// transaction must take precedence over its cached registration UID.
	if _, err := tx.ExecContext(ctx, "DELETE FROM management_objects WHERE kind='clusters' AND name='remote'"); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.RefreshIn(ctx, tx, pin, prior.Target); err == nil {
		t.Fatal("cached registration outlived the transaction's deletion")
	}
}

func TestStandaloneDiscoveryDoesNotInventLocalCluster(t *testing.T) {
	home := fakeKubeClientWithClusters()
	reg := kube.NewRegistry("local")
	reg.SetManagement(home)
	rr := doClusters(t, mountClustersRouter(t, home, reg), http.MethodGet, "/clusters/", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	var out clustersListResp
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Items == nil || len(out.Items) != 0 {
		t.Fatalf("expected empty array, got %+v", out.Items)
	}
}

func TestStandaloneFleetDiscoversOnlyManagementRegistrations(t *testing.T) {
	registration := newCluster("offline", nil, nil)
	testObjectIdentity(registration)
	home := fakeKubeClientWithClusters(registration)
	reg := kube.NewRegistry("local")
	reg.SetManagement(home)
	h := fleetHandler{reg: reg}
	items, issues := h.candidates(t.Context(), "")
	if len(issues) != 0 || len(items) != 1 || items[0].id != "offline" {
		t.Fatalf("items=%+v issues=%+v", items, issues)
	}
}

func TestStandaloneFleetEmptyIsComplete(t *testing.T) {
	reg := kube.NewRegistry("local")
	reg.SetManagement(fakeKubeClientWithClusters())
	h := fleetHandler{reg: reg}
	items, issues := h.candidates(t.Context(), "")
	if len(items) != 0 || len(issues) != 0 {
		t.Fatalf("items=%+v issues=%+v", items, issues)
	}
}
