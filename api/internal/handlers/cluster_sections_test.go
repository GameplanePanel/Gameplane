package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

func TestClusterUsageReportsMeasuredCapacity(t *testing.T) {
	nodes := []corev1.Node{*readyNode("sampled", true, "2", "1Gi"), *readyNode("missing", true, "8", "3Gi")}
	out := aggregateClusterUsage(nodes, map[string]nodeUsage{"sampled": {cpuCores: 0, memoryBytes: 1024}})
	cpu, memory := out["cpu"], out["memory"]
	if cpu.Capacity != 10 || cpu.MeasuredCapacity != 2 || cpu.Used == nil || *cpu.Used != 0 ||
		memory.Capacity != 4<<30 || memory.MeasuredCapacity != 1<<30 || memory.Used == nil || *memory.Used != 1024 {
		t.Fatalf("unexpected aggregate: %#v", out)
	}
	if got := aggregateClusterUsage(nodes, nil)["cpu"]; got.Used != nil || got.MeasuredCapacity != 0 || got.Capacity != 10 {
		t.Fatalf("missing samples: %#v", got)
	}
}

func TestClusterInventorySectionsAndFleetProjection(t *testing.T) {
	home := inventoryClient("private-home-node", "v1.30.0", "1Gi")
	west := inventoryClient("private-west-node", "v1.31.0", "4Gi")
	reg := clusterTestRegistry(home)
	reg.Set("west", west)
	router := chi.NewRouter()
	router.Use(rbac.Middleware(reg))
	MountCluster(router, reg, nil, "central-build", true, "edge")
	MountFleet(router, reg, nil)
	for _, tc := range []struct {
		key, route, field, hidden, denied string
	}{
		{"cluster:health:read", "/cluster/info", "version", "clusterOps", "/cluster/stats"},
		{"cluster:nodes:read", "/cluster", "nodes", "version", "/cluster/info"},
		{"cluster:storage:read", "/cluster/stats", "usedStorageBytes", "nodes", "/cluster"},
		{"cluster:usage:read", "/cluster/stats", "usage", "nodes", "/cluster/info"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			reader := inventoryUser("west", "*", tc.key)
			west.Typed.(*kubefake.Clientset).ClearActions()
			read := inventoryRequest(t, router, reader, http.MethodGet, tc.route+"?cluster=west")
			var fields map[string]json.RawMessage
			if read.Code != 200 || json.Unmarshal(read.Body.Bytes(), &fields) != nil || fields[tc.field] == nil || fields[tc.hidden] != nil {
				t.Fatalf("section %s: %d %s", tc.route, read.Code, read.Body)
			}
			item := inventoryRequest(t, router, reader, http.MethodGet, "/fleet/inventory?cluster=west")
			if item.Code != 200 || strings.Contains(item.Body.String(), "private-home-node") ||
				strings.Contains(item.Body.String(), "private-west-node") != (tc.key == "cluster:nodes:read") {
				t.Fatalf("fleet projection: %d %s", item.Code, item.Body)
			}
			var result struct {
				Items []struct {
					Cluster     string
					View, Stats map[string]json.RawMessage
				}
			}
			if json.Unmarshal(item.Body.Bytes(), &result) != nil || len(result.Items) != 1 || result.Items[0].Cluster != "west" {
				t.Fatalf("missing authorized fleet item: %s", item.Body)
			}
			stats, view := result.Items[0].Stats, result.Items[0].View
			if (stats["usage"] != nil) != (tc.key == "cluster:usage:read") || (stats["usedStorageBytes"] != nil) != (tc.key == "cluster:storage:read") ||
				(view["nodes"] != nil) != (tc.key == "cluster:nodes:read") || (view["connected"] != nil) != (tc.key == "cluster:health:read") {
				t.Fatalf("adjacent inventory fields returned: %s", item.Body)
			}
			for _, action := range west.Typed.(*kubefake.Clientset).Actions() {
				if action.GetResource().Resource == "persistentvolumes" && tc.key != "cluster:storage:read" {
					t.Fatal("projection fetched unrelated storage")
				}
			}
			if inventoryRequest(t, router, reader, "GET", tc.denied+"?cluster=west").Code != 403 ||
				inventoryRequest(t, router, reader, "GET", tc.route+"?cluster=local").Code != 403 ||
				inventoryRequest(t, router, inventoryUser("west", "games", tc.key), "GET", tc.route+"?cluster=west").Code != 403 {
				t.Fatal("section or cluster boundary was not enforced")
			}
		})
	}
}
