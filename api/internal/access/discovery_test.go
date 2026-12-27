package access

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func TestDiscoveryCandidatesIn(t *testing.T) {
	f := newPolicy(t)
	id := scope.WorkloadIdentity{
		Cluster: "local", RegistrationUID: "registration-a",
		Namespace: "games", NamespaceUID: "namespace-a",
	}
	server := func(name string) unstructured.Unstructured {
		var row unstructured.Unstructured
		row.SetName(name)
		row.SetNamespace(id.Namespace)
		row.SetUID(types.UID(name + "-uid"))
		return row
	}
	check := func(actor int64, items []unstructured.Unstructured, want map[string]bool) {
		t.Helper()
		reader := &inventoryCounter{Reader: f.replica.DB}
		got, err := discoveryCandidatesIn(t.Context(), reader, actor, id, items)
		if err != nil {
			t.Fatal(err)
		}
		// nil requires exact evaluation of every row. An empty map rules all out.
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("actor %d, %d rows: candidates %#v, want %#v", actor, len(items), got, want)
		}
		// At most one read each for principal, primary permissions and workload
		// bindings, plus at most one membership read per 200 input rows.
		if limit := 3 + (len(items)+199)/200; reader.queries > limit {
			t.Fatalf("%d rows: got %d discovery reads, want at most %d", len(items), reader.queries, limit)
		}
	}

	rows := make([]unstructured.Unstructured, 2000)
	for i := range rows {
		rows[i] = server(fmt.Sprintf("server-%d", i+1))
	}
	view := sa.Grant{Action: "server.view"}
	f.direct(target("server-1"), "viewer")
	f.direct(target("server-200"), "", view)
	f.direct(target("server-201"), "viewer")
	f.direct(target("server-2000"), "", view)

	// A matching server UID in a former registration or namespace does not
	// carry over. A replacement in this namespace cannot inherit by name.
	oldCluster := target("server-2")
	oldCluster.RegistrationUID = "registration-b"
	f.direct(oldCluster, "viewer")
	oldNamespace := target("server-3")
	oldNamespace.NamespaceUID = "namespace-b"
	f.direct(oldNamespace, "", view)
	f.direct(target("server-4"), "viewer")
	rows[3].SetUID("replacement-uid")

	// Keep all chunk boundaries distinct and non-owned.
	want := map[string]bool{}
	for _, n := range []int{1, 200, 201, 2000} {
		want[fmt.Sprintf("server-%d-uid", n)] = true
		check(alex, rows[:n], want)
	}

	owner := server("owned")
	owner.SetAnnotations(map[string]string{"gameplane.local/owner-id": fmt.Sprint(alex)})
	orphan := server("orphan")
	orphan.SetAnnotations(map[string]string{"gameplane.local/owner-id": "999999"})
	mixed := []unstructured.Unstructured{owner, orphan, rows[0], rows[4]}
	check(alex, mixed, map[string]bool{"owned-uid": true, "server-1-uid": true})
	foreign := owner.DeepCopy()
	foreign.SetNamespace("other")
	missing := owner.DeepCopy()
	missing.SetUID("")
	check(alex, []unstructured.Unstructured{*foreign, *missing}, map[string]bool{})
	check(999999, mixed, map[string]bool{})

	// The sibling now has access through a workload role alone.
	f.binding(target("server-5"), "games-viewer", "games", "namespace-a", "viewer")
	check(alex, mixed, nil)
	f.exec("UPDATE users SET suspended=1 WHERE id=?", alex)
	check(alex, mixed, map[string]bool{})
}
