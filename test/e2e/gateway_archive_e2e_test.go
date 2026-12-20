//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// Give the uploader and confirmer only their direct grants. The paired
// servers have the same name and independent volumes and identities.
func (p *gatewayParity) archiveConfirmation(t *testing.T) {
	const ns = "gameplane-games"
	server, template := p.name+"-ar", p.template+"-ar"
	type site struct {
		env                  *Env
		cluster, uid, marker string
	}
	sites := []*site{{env: envInstance, cluster: "local"}, {env: p.remote, cluster: p.cluster}}
	checkData := func(t *testing.T, s *site) {
		t.Helper()
		s.env.Eventually(t, 3*time.Minute, func() (bool, string) {
			if ready, err := s.env.PodIsReady(t.Context(), ns, server+"-0"); err != nil || !ready {
				return false, fmt.Sprintf("%s pod not ready (%v)", s.cluster, err)
			}
			out, err := s.env.Kubectl(t.Context(), "-n", ns, "exec", "pod/"+server+"-0", "-c", "game", "--", "cat", "/data/site.txt")
			return err == nil && strings.TrimSpace(out) == s.marker, fmt.Sprintf("%s marker = %q (%v), want %q", s.cluster, out, err, s.marker)
		})
	}
	for _, s := range sites {
		s.marker = "original-" + s.cluster
		gs := p.createFixture(t, s.env, server, template, map[string]any{
			"displayName": "Archive permissions", "game": "busybox", "version": "1", "image": "busybox:1.36",
			"command": []any{"sh", "-c", "test -f /data/site.txt || echo " + s.marker + " >/data/site.txt; sleep 3600"},
			"storage": map[string]any{"mountPath": "/data", "size": "64Mi"},
			"ports":   []any{map[string]any{"name": "noop", "containerPort": int64(12345), "protocol": "TCP", "advertise": true}},
		})
		s.uid = string(gs.GetUID())
	}
	if sites[0].uid == "" || sites[1].uid == "" || sites[0].uid == sites[1].uid {
		t.Fatal("paired archive targets need distinct UIDs")
	}
	for _, s := range sites {
		checkData(t, s)
	}

	for _, s := range sites {
		t.Run(s.cluster, func(t *testing.T) {
			q := "?namespace=" + ns + "&cluster=" + url.QueryEscape(s.cluster)
			access := "/servers/" + server + "/access"
			member := func(action string) *APIClient {
				t.Helper()
				_, client, subject := p.newGatewayMember(t, "e2e-archive")
				changeDirectMemberAt(t, p.admin, access+"/members", q, subject, "invite", nil,
					map[string]string{"action": "server.view"}, map[string]string{"action": "restores.view"}, map[string]string{"action": action})
				client.serverUID = s.uid
				return client
			}
			stager, confirmer := member("restores.upload"), member("restores.applyExisting")
			preview := func(c *APIClient, ref map[string]any, want string) {
				t.Helper()
				item := map[string]any{"action": "restores.upload", "operation": map[string]string{"transport": "HTTP", "name": "POST /restores:upload"}}
				if ref != nil {
					item["action"], item["resource"] = "restores.applyExisting", ref
					item["operation"] = map[string]string{"transport": "HTTP", "name": "POST /restores/{name}:confirm"}
				}
				data := p.expect(t, c, http.MethodPost, access+"/preview"+q, map[string]any{"expectedUid": s.uid, "requests": []any{item}}, http.StatusOK)
				var got []struct{ Status string }
				if json.Unmarshal(data, &got) != nil || len(got) != 1 || got[0].Status != want {
					t.Fatalf("preview %s: %s, want %s", item["action"], data, want)
				}
			}
			marker := "restored-" + s.cluster
			data := buildZip(t, [][2]string{{"site.txt", marker}})
			upload := func(c *APIClient, want int) []byte {
				t.Helper()
				code, body, err := archiveUploadAt(c, s.cluster, ns, server, "zip", "paired.zip", template, bytes.NewReader(data), int64(len(data)))
				if err != nil || code != want {
					t.Fatalf("upload: status %d, want %d (%v): %s", code, want, err, body)
				}
				return body
			}
			preview(confirmer, nil, "denied")
			upload(confirmer, http.StatusForbidden)
			preview(stager, nil, "permitted")
			var selection struct{ Restore, RestoreUID string }
			if err := json.Unmarshal(upload(stager, http.StatusAccepted), &selection); err != nil || selection.Restore == "" || selection.RestoreUID == "" {
				t.Fatalf("missing staged restore identity: %v", err)
			}
			name := selection.Restore
			restores := s.env.Dyn.Resource(restoreGVR).Namespace(ns)
			uid := types.UID(selection.RestoreUID)
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
				defer cancel()
				opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}
				if err := restores.Delete(ctx, name, opts); err != nil && !apierrors.IsNotFound(err) {
					t.Errorf("delete staged restore %s: %v", name, err)
				}
			})
			staged := archiveWaitRestorePhaseAt(t, s.env, ns, name, "AwaitingConfirmation", 5*time.Minute)
			if string(staged.GetUID()) != selection.RestoreUID || staged.GetAnnotations()["gameplane.local/access-server-uid"] != s.uid || staged.GetGeneration() < 1 {
				t.Fatal("staged archive lacks the selected Restore and GameServer identities")
			}
			confirm := func(c *APIClient, generation int64, decision string, want int) {
				t.Helper()
				preview(c, map[string]any{"name": name, "uid": selection.RestoreUID, "generation": generation}, decision)
				p.expect(t, c, http.MethodPost, "/restores/"+name+":confirm"+q, map[string]any{"uid": selection.RestoreUID, "generation": generation}, want)
			}
			generation := staged.GetGeneration()
			confirm(stager, generation, "denied", http.StatusNotFound)
			confirm(confirmer, generation+1, "unavailable", http.StatusConflict)
			current, err := restores.Get(t.Context(), name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if confirmed, _, err := unstructured.NestedBool(current.Object, "spec", "upload", "confirmed"); err != nil || confirmed || current.GetUID() != staged.GetUID() || current.GetGeneration() != generation {
				t.Fatal("refused confirmation changed the restore")
			}
			checkData(t, s)
			confirm(confirmer, generation, "permitted", http.StatusAccepted)
			done := archiveWaitRestorePhaseAt(t, s.env, ns, name, "Succeeded", 7*time.Minute)
			if done.GetUID() != staged.GetUID() {
				t.Fatal("a replacement restore completed")
			}
			s.marker = marker
			for _, peer := range sites {
				checkData(t, peer)
			}
		})
	}
}
