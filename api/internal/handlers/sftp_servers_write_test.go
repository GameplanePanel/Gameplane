package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// The SFTP server listing carries the file-access check's write decision per server: a cluster-wide
// servers:read user may write only the server they own.
func TestSFTPServersUnit_ListCarriesWrite(t *testing.T) {
	env := newSFTPLoginEnv(t)
	_, id := env.seedUser(t, "x")
	env.fake.items = []unstructured.Unstructured{
		sftpFakeServer(scope.DefaultNamespace, "mine", id),
		sftpFakeServer(scope.DefaultNamespace, "theirs", id+1),
	}
	seedRole(t, env.store, "sftp-list-reader", "servers:read")
	pgBind(t, env.store, id, "sftp-list-reader")
	rr := env.listServers(t, env.serverToken(t, id))
	var out struct {
		Items []sftpServerItem `json:"items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("status %d err %v body %s", rr.Code, err, rr.Body.String())
	}
	got := map[string]bool{}
	for _, it := range out.Items {
		got[it.Server] = it.Write
	}
	if len(got) != 2 {
		t.Fatalf("items = %+v, want both servers", out.Items)
	}
	if !got["mine"] {
		t.Errorf("owned server: write = false, want true")
	}
	if got["theirs"] {
		t.Errorf("read-only server: write = true, want false")
	}
}
