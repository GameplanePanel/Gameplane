package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// A list and the subsequent live GET must describe the same child and server.
// Supply metadata from the broader collection even when no row is visible.
func selectedCollectionRemote(t *testing.T) *kube.Client {
	t.Helper()
	remote := fleetTestClient()
	client := remote.Dynamic.(*dynamicfake.FakeDynamicClient)
	for resource, kind := range map[string]string{
		"servers": "GameServer", "backups": "Backup", "schedules": "BackupSchedule", "restores": "Restore",
	} {
		row := fleetObject(kind, scope.DefaultNamespace, "arena", "remote-"+resource)
		if resource == "servers" {
			row.SetAnnotations(map[string]string{ownerIDAnnotation: "45"})
		} else {
			row.SetAnnotations(map[string]string{access.RecoveryServerUID: "remote-servers"})
			row.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "arena"}}
		}
		gvr := kube.GVRs[resource]
		if err := client.Tracker().Create(gvr, row, scope.DefaultNamespace); err != nil {
			t.Fatal(err)
		}
		client.PrependReactor("list", gvr.Resource, func(action clienttesting.Action) (bool, runtime.Object, error) {
			if action.GetNamespace() != scope.DefaultNamespace {
				return false, nil, nil
			}
			list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*row.DeepCopy()}}
			list.SetAPIVersion(row.GetAPIVersion())
			list.SetKind(kind + "List")
			list.SetResourceVersion("12345")
			list.SetContinue("private-cursor")
			list.SetSelfLink("/private/collection")
			remaining := int64(17)
			list.SetRemainingItemCount(&remaining)
			return true, list, nil
		})
	}
	return remote
}

func TestSelectedCollectionsIsolateInaccessibleScopes(t *testing.T) {
	local := fleetObject("GameServer", scope.DefaultNamespace, "arena", "local-servers")
	reg := clusterTestRegistry(fleetTestClient(local))
	reg.Set("remote", selectedCollectionRemote(t))
	reg.Set("empty", fleetTestClient())
	reg.Set("offline", unavailableFleetClient())
	unresolved := fleetTestClient()
	reg.Set("unresolved", unresolved)
	rt := fleetTestRuntime(t, reg)
	unresolved.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if a.(clienttesting.GetAction).GetName() == scope.DefaultNamespace {
			return true, nil, errors.New("private namespace lookup error")
		}
		return false, nil, nil
	})
	reader := inventoryUser("local", "*", "servers:read")
	admin := &auth.User{ID: 43, Role: "admin"}
	offlineReader := inventoryUser("offline", "*", "servers:read")
	offlineReader.ID = 44
	owner := &auth.User{ID: 45}
	router := fleetTestRoutes(t, rt, reader, admin, offlineReader, owner)

	for _, tc := range []struct{ path, kind, resource string }{
		{"/servers", "GameServerList", "servers"},
		{"/users/me/servers", "GameServerList", "servers"},
		{"/backups", "BackupList", "backups"},
		{"/schedules", "BackupScheduleList", "schedules"},
		{"/restores", "RestoreList", "restores"},
	} {
		t.Run(tc.path[1:], func(t *testing.T) {
			request := func(actor *auth.User, query string, status int) string {
				t.Helper()
				rr := inventoryRequest(t, router, actor, http.MethodGet, tc.path+query)
				body := rr.Body.String()
				if rr.Code != status || strings.Contains(body, "private upstream error") || strings.Contains(body, "private namespace lookup error") {
					t.Fatalf("actor %d GET %s%s: want %d with no private diagnostics, got %d %s",
						actor.ID, tc.path, query, status, rr.Code, rr.Body)
				}
				return body
			}
			collection := func(actor *auth.User, query, uid string) string {
				t.Helper()
				body := request(actor, query, http.StatusOK)
				var list struct {
					APIVersion string                      `json:"apiVersion"`
					Kind       string                      `json:"kind"`
					Metadata   *metav1.ListMeta            `json:"metadata"`
					Items      []unstructured.Unstructured `json:"items"`
				}
				if err := json.Unmarshal([]byte(body), &list); err != nil {
					t.Fatal(err)
				}
				if list.APIVersion != "gameplane.local/v1alpha1" || list.Kind != tc.kind || list.Items == nil {
					t.Fatalf("unexpected list for %s%s: %s", tc.path, query, body)
				}
				if tc.path == "/users/me/servers" || uid == "" || actor == owner {
					if list.Metadata != nil {
						t.Fatalf("projected list includes Kubernetes metadata: %s", body)
					}
				} else if actor == admin && (list.Metadata == nil || list.Metadata.ResourceVersion != "12345") {
					t.Fatalf("authorized collection lost its resource version: %s", body)
				}
				if m := list.Metadata; m != nil && (m.SelfLink != "" || m.Continue != "" || m.RemainingItemCount != nil) {
					t.Fatalf("pagination reveals the broader collection: %s", body)
				}
				if uid == "" {
					if len(list.Items) != 0 {
						t.Fatalf("unexpected rows for %s%s: %s", tc.path, query, body)
					}
				} else if len(list.Items) != 1 || list.Items[0].GetName() != "arena" || string(list.Items[0].GetUID()) != uid {
					t.Fatalf("expected only %s for %s%s: %s", uid, tc.path, query, body)
				} else if tc.resource != "servers" && (strAt(&list.Items[0], "accessTarget", "uid") != "remote-servers" ||
					strAt(&list.Items[0], "accessTarget", "name") != "arena") {
					t.Fatalf("recovery row lost its server identity: %s", body)
				}
				return body
			}

			empty := collection(reader, "?cluster=empty", "")
			for _, cluster := range []string{"missing", "remote", "unresolved", "offline"} {
				if got := collection(reader, "?cluster="+cluster, ""); got != empty {
					t.Fatalf("cluster %q distinguishable from an empty scope: %q vs %q", cluster, got, empty)
				}
			}
			collection(admin, "?cluster=remote", "remote-"+tc.resource)
			request(admin, "?cluster=missing", http.StatusBadRequest)
			request(admin, "?cluster=offline", http.StatusInternalServerError)
			if tc.resource == "servers" {
				collection(owner, "?cluster=remote", "remote-servers")
				collection(reader, "", "local-servers")
				collection(reader, "?cluster=local&namespace="+scope.DefaultNamespace, "local-servers")
				request(offlineReader, "?cluster=offline", http.StatusInternalServerError)
			}

			for _, query := range []string{"?cluster=remote&cluster=missing", "?namespace=a&namespace=b", "?cluster=*"} {
				request(reader, query, http.StatusBadRequest)
			}
			request(reader, "?cluster=remote&namespace=*", http.StatusForbidden)
			request(reader, "?cluster=remote&namespace=outside-allowlist", http.StatusForbidden)
			request(reader, "?cluster=missing&namespace=outside-allowlist", http.StatusForbidden)
		})
	}
}
