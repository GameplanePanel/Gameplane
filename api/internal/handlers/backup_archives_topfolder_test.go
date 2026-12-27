package handlers

import (
	"net/http"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// newTopFolderFixtureClient holds one upload Restore awaiting confirmation at
// generation 3. topFolder is its status.upload.topFolder; "" leaves it unset.
func newTopFolderFixtureClient(t *testing.T, topFolder string) *kube.Client {
	t.Helper()
	u := newUploadRestoreFixture("alpha-restore-1", "AwaitingConfirmation", 3, false)
	upload := map[string]any{"kind": "plain"}
	if topFolder != "" {
		upload["topFolder"] = topFolder
	}
	if err := unstructured.SetNestedMap(u.Object, upload, "status", "upload"); err != nil {
		t.Fatal(err)
	}
	return fakeRestoreClient(u)
}

func topFolderSpec(t *testing.T, k *kube.Client) (confirmed bool, drop bool, dropSet bool) {
	t.Helper()
	u, err := k.Dynamic.Resource(kube.GVRRestore).Namespace(scope.DefaultNamespace).Get(t.Context(), "alpha-restore-1", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get restore: %v", err)
	}
	confirmed, _, _ = unstructured.NestedBool(u.Object, "spec", "upload", "confirmed")
	drop, dropSet, _ = unstructured.NestedBool(u.Object, "spec", "upload", "dropTopFolder")
	return confirmed, drop, dropSet
}

// An archive with a top folder cannot be confirmed until the user says what to
// do with the folder, and nothing is changed by the refused request.
func TestRestoreConfirmTopFolderNeedsChoice(t *testing.T) {
	store := newTestStore(t)
	k := newTopFolderFixtureClient(t, "world")
	h := newUploadTestHandler(t, store, k)
	rr := doConfirm(t, newUploadTestRouter(h), "alpha-restore-1", `{"uid":"`+testRestoreUID+`","generation":3}`)
	expectBackupRefusal(t, rr, http.StatusBadRequest, "server.restore.confirm.top_folder_choice_required")
	if confirmed, _, dropSet := topFolderSpec(t, k); confirmed || dropSet {
		t.Fatalf("refused confirm changed the restore: confirmed %v, dropTopFolder set %v", confirmed, dropSet)
	}
	rows := readBackupAuditRows(t, store)
	if len(rows) != 1 || rows[0].Path != "/restores/alpha-restore-1:confirm" || rows[0].Status != http.StatusBadRequest {
		t.Fatalf("audit rows %+v, want one 400 refusal row", rows)
	}
}

func TestRestoreConfirmTopFolderRecordsChoice(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"use the contents", `{"uid":"` + testRestoreUID + `","generation":3,"dropTopFolder":true}`, true},
		{"keep the folder", `{"uid":"` + testRestoreUID + `","generation":3,"dropTopFolder":false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			k := newTopFolderFixtureClient(t, "world")
			h := newUploadTestHandler(t, store, k)
			rr := doConfirm(t, newUploadTestRouter(h), "alpha-restore-1", tc.body)
			if rr.Code != http.StatusAccepted {
				t.Fatalf("status %d, want 202; body=%s", rr.Code, rr.Body)
			}
			confirmed, drop, dropSet := topFolderSpec(t, k)
			if !confirmed || !dropSet || drop != tc.want {
				t.Fatalf("confirmed %v, dropTopFolder %v (set %v), want confirmed with %v", confirmed, drop, dropSet, tc.want)
			}
		})
	}
}

// The choice means nothing for an archive without a top folder, so it is not
// stored there.
func TestRestoreConfirmIgnoresChoiceWithoutTopFolder(t *testing.T) {
	store := newTestStore(t)
	k := newTopFolderFixtureClient(t, "")
	h := newUploadTestHandler(t, store, k)
	rr := doConfirm(t, newUploadTestRouter(h), "alpha-restore-1", `{"uid":"`+testRestoreUID+`","generation":3,"dropTopFolder":true}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status %d, want 202; body=%s", rr.Code, rr.Body)
	}
	if confirmed, _, dropSet := topFolderSpec(t, k); !confirmed || dropSet {
		t.Fatalf("confirmed %v, dropTopFolder set %v, want confirmed without the choice", confirmed, dropSet)
	}
}
