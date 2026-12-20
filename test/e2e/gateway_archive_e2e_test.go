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

const archivePairNamespace = "gameplane-games"

type archiveSite struct {
	pair                         *gatewayParity
	env                          *Env
	server, cluster, uid, marker string
	backupUID                    string
}

func (s *archiveSite) query() string {
	return "?namespace=" + archivePairNamespace + "&cluster=" + url.QueryEscape(s.cluster)
}

func (s *archiveSite) member(t *testing.T, actions ...string) *APIClient {
	t.Helper()
	_, client, subject := s.pair.newGatewayMember(t, "e2e-archive")
	grants := []any{map[string]string{"action": "server.view"}}
	for _, action := range actions {
		grants = append(grants, map[string]string{"action": action})
	}
	changeDirectMemberAt(t, s.pair.admin, "/servers/"+s.server+"/access/members", s.query(), subject, "invite", nil, grants...)
	client.serverUID = s.uid
	return client
}

func (s *archiveSite) preview(t *testing.T, c *APIClient, action string, ref map[string]any, want string) {
	t.Helper()
	operation := map[string]string{
		"backups.view":           "GET /backups/{name}",
		"backups.download":       "GET /backups/{name}:download",
		"restores.upload":        "POST /restores:upload",
		"restores.applyExisting": "POST /restores/{name}:confirm",
	}[action]
	item := map[string]any{"action": action, "operation": map[string]string{"transport": "HTTP", "name": operation}}
	if ref != nil {
		item["resource"] = ref
	}
	path := "/servers/" + s.server + "/access/preview" + s.query()
	data := s.pair.expect(t, c, http.MethodPost, path, map[string]any{"expectedUid": s.uid, "requests": []any{item}}, http.StatusOK)
	var got []struct{ Status string }
	if json.Unmarshal(data, &got) != nil || len(got) != 1 || got[0].Status != want {
		t.Fatalf("preview %s: %s, want %s", action, data, want)
	}
}

// Both backups stay live while each site is checked. Selecting the other
// site's UID must not serve either archive, even to a permitted downloader.
func (s *archiveSite) download(t *testing.T, backup, otherUID string) {
	t.Helper()
	history := s.member(t, "backups.view")
	downloader := s.member(t, "backups.view", "backups.download")
	ref := map[string]any{"name": backup, "uid": s.backupUID}
	path := "/backups/" + backup
	s.preview(t, history, "backups.view", ref, "permitted")
	data := s.pair.expect(t, history, http.MethodGet, path+s.query(), nil, http.StatusOK)
	var record struct{ Metadata struct{ Name, UID string } }
	if json.Unmarshal(data, &record) != nil || record.Metadata.Name != backup || record.Metadata.UID != s.backupUID {
		t.Fatalf("%s history returned wrong backup %q, UID %q", s.cluster, record.Metadata.Name, record.Metadata.UID)
	}
	get := func(client *APIClient, uid, decision string, code int) []byte {
		t.Helper()
		s.preview(t, client, "backups.download", map[string]any{"name": backup, "uid": uid}, decision)
		urlPath := path + ":download" + s.query() + "&format=zip&expectedUID=" + url.QueryEscape(uid)
		return s.pair.expect(t, client, http.MethodGet, urlPath, nil, code)
	}
	get(history, s.backupUID, "denied", http.StatusForbidden)
	get(downloader, otherUID, "unavailable", http.StatusNotFound)
	body := get(downloader, s.backupUID, "permitted", http.StatusOK)
	if marker, ok := readZip(t, body).find("site.txt"); !ok || strings.TrimSpace(string(marker)) != s.marker {
		t.Fatalf("%s archive marker = %q, want %q", s.cluster, marker, s.marker)
	}
}

// Four independent accounts on each site exercise the archive duties with
// the same server name and distinct identities, data volumes and repositories.
func (p *gatewayParity) archiveConfirmation(t *testing.T) {
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 15*time.Second)
		defer cancel()
		out, err := p.remote.Kubectl(ctx, "-n", "gameplane-system", "logs", "deployment/gameplane-gateway", "--tail=100")
		if err != nil {
			t.Log("gateway archive diagnostics unavailable")
			return
		}
		for line := range strings.SplitSeq(out, "\n") {
			if strings.Contains(line, "gateway archive worker request failed") {
				t.Log(line)
			}
		}
	})
	const ns = archivePairNamespace
	server, template := p.name+"-ar", p.template+"-ar"
	sites := []*archiveSite{
		{pair: p, env: envInstance, cluster: "local", server: server},
		{pair: p, env: p.remote, cluster: p.cluster, server: server},
	}
	checkData := func(t *testing.T, s *archiveSite) {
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

	t.Run("download", func(t *testing.T) {
		ensureResticRepo(t)
		if err := resticWarmup(p.remote); err != nil {
			t.Fatalf("remote restic warm-up: %v", err)
		}
		backup := server + "-b"
		for _, s := range sites {
			bk := createBackupAt(t, s.env, ns, backup, server, "e2e-restic-creds", "repo")
			s.backupUID = string(bk.GetUID())
		}
		if sites[0].backupUID == sites[1].backupUID {
			t.Fatal("paired archives need distinct Backup UIDs")
		}
		for i, s := range sites {
			t.Run(s.cluster, func(t *testing.T) {
				waitBackupSucceededAt(t.Context(), t, s.env, ns, backup, 5*time.Minute)
				s.download(t, backup, sites[1-i].backupUID)
			})
		}
	})

	for _, s := range sites {
		t.Run(s.cluster, func(t *testing.T) {
			q := s.query()
			stager := s.member(t, "restores.view", "restores.upload")
			confirmer := s.member(t, "restores.view", "restores.applyExisting")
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
			s.preview(t, confirmer, "restores.upload", nil, "denied")
			upload(confirmer, http.StatusForbidden)
			s.preview(t, stager, "restores.upload", nil, "permitted")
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
				s.preview(t, c, "restores.applyExisting", map[string]any{"name": name, "uid": selection.RestoreUID, "generation": generation}, decision)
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
	t.Run("stopped-files", func(t *testing.T) {
		sites[1].stoppedFiles(t, sites[0].uid)
		checkData(t, sites[0])
	})
}

// A read on a stopped server uses a separate agent pod. A stale pin must
// not provision that pod, and a good read must leave the game stopped.
func (s *archiveSite) stoppedFiles(t *testing.T, otherUID string) {
	t.Helper()
	selected := *s.pair.client
	selected.serverUID = s.uid
	path := "/servers/" + s.server
	s.pair.expect(t, &selected, http.MethodPost, path+":stop"+s.query(), nil, http.StatusAccepted)
	pods := s.env.K8s.CoreV1().Pods(archivePairNamespace)
	stopped := func() (bool, string) {
		_, err := pods.Get(t.Context(), s.server+"-0", metav1.GetOptions{})
		return apierrors.IsNotFound(err), fmt.Sprintf("game pod still present or unavailable: %v", err)
	}
	s.env.Eventually(t, 3*time.Minute, stopped)
	read := path + "/files/read" + s.query() + "&path=/site.txt"
	stale := selected
	stale.serverUID = otherUID
	s.pair.expect(t, &stale, http.MethodGet, read, nil, http.StatusConflict)
	s.pair.expect(t, s.member(t, "backups.view"), http.MethodGet, read, nil, http.StatusForbidden)
	gs, err := s.env.Dyn.Resource(gameServerGVR).Namespace(archivePairNamespace).Get(t.Context(), s.server, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(gs.GetUID()) != s.uid || gs.GetAnnotations()["gameplane.local/files-requested-at"] != "" {
		t.Fatal("denied read changed the stopped server or requested a file agent")
	}
	got := s.pair.expect(t, &selected, http.MethodGet, read, nil, http.StatusOK)
	if strings.TrimSpace(string(got)) != s.marker {
		t.Fatalf("stopped server marker = %q, want %q", got, s.marker)
	}
	pod, err := pods.Get(t.Context(), s.server+"-files", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	owner := metav1.GetControllerOf(pod)
	if owner == nil || string(owner.UID) != s.uid || pod.Labels["app.kubernetes.io/name"] != "gameplane-files" {
		t.Fatal("stopped server read did not use its own file-only pod")
	}
	if ok, why := stopped(); !ok {
		t.Fatal(why)
	}
}
