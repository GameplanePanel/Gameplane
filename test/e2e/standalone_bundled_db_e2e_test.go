//go:build e2e

package e2e

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestStandaloneBundledDB_Lifecycle installs a panel-only release with
// api.db.driver=postgres and no connection of its own (spec 055 US1, FR-001):
// the chart creates the panel database with three copies beside the panel.
// The first administrator signs in, registers this Kind cluster, and the
// registration is still readable after the API restarts, so the data and the
// key outlive the Pod. The cleanup deletes the namespace, and with it the
// database that `helm uninstall` keeps.
func TestStandaloneBundledDB_Lifecycle(t *testing.T) {
	requireBundledDB(t)
	p := &standalonePanel{t: t, password: recoveryRandom(t), extraSets: []string{"api.db.driver=postgres"}}
	p.install(standaloneAllowedCIDR(t))
	p.checkDeployment()
	bundledDBWaitHealthy(t, standaloneNamespace, 3, 5*time.Minute)

	p.bootstrapAdmin()
	admin := p.login()
	defer admin.Close()
	var installation struct {
		Standalone bool `json:"standalone"`
	}
	p.decode(p.expect(admin, http.MethodGet, "/admin/installation", nil, http.StatusOK), &installation)
	if !installation.Standalone {
		t.Fatal("the panel does not report a standalone install")
	}
	p.requireNoClusters(admin)

	account := standaloneRemoteAccount(t, "standalone-bundled-db-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	p.expect(admin, http.MethodPost, "/clusters", map[string]any{
		"name": standaloneCluster, "displayName": "Kind remote",
		"kubeconfig": standaloneKubeconfig(t, "https://kubernetes.default.svc", account, false),
	}, http.StatusCreated)
	p.waitHealthy(admin)

	p.restart()
	admin.Close()
	admin = p.login()
	defer admin.Close()
	p.waitHealthy(admin)

	// The administrator is a row in the bundled database, not in a file.
	cluster, err := bundledDBGet(t.Context(), standaloneNamespace)
	if err != nil {
		t.Fatal(err)
	}
	primary, _, _ := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
	out, err := bundledDBQuery(t.Context(), standaloneNamespace, primary, "SELECT count(*) FROM users WHERE username = 'admin'")
	if err != nil || out != "1" {
		t.Fatalf("administrator in the database: %q (%v)", out, err)
	}
}
