//go:build e2e

// Dual-cluster coverage for the multi-cluster `?cluster=` request dispatch
// (api/internal/scope.ResolveCluster, api/internal/kube.Registry) and the
// RBAC cluster dimension (api/internal/rbac, migration
// 004_cluster_rbac.sql). Every other test in this package runs against the
// single kind cluster the harness in env.go/e2e_suite_test.go stands up
// ("cluster A" / envInstance, registered under the API's fixed id "local").
// This file additionally requires a SECOND, independent kind cluster
// ("cluster B") to prove a GameServer created via `?cluster=<B>` actually
// lands on the other cluster's Kubernetes API — not just behind a query
// param that the handler ignores — and that a viewer bound only to "local"
// cannot see it.
//
// # Infra this test assumes
//
//   - A second kind cluster is already up, with the same Gameplane chart
//     installed (CRDs + operator: cluster B needs its own operator to
//     reconcile the GameServer this test creates there, per "the operator
//     is authoritative" — see CLAUDE.md rule 10 and
//     docs/install.md#registering-an-additional-cluster). It must be
//     reachable at kubeconfig context "kind-<name>", where <name> comes
//     from GAMEPLANE_E2E_CLUSTER_B (default "gameplane-e2e-b").
//   - The dedicated CI job "e2e-multicluster" in .github/workflows/ci.yaml
//     brings this up by calling `deploy/kind/e2e.sh up gameplane-e2e-b e2e`
//     — the exact same script and image tag as the primary cluster — right
//     after standing up cluster A the normal way.
//   - `kind` and `docker` CLIs on PATH (already required transitively by
//     deploy/kind/e2e.sh).
//
// # Why a raw docker-network IP, not the kubeconfig `kind` hands out
//
// Registering cluster B (POST /clusters) needs a kubeconfig that is
// reachable from INSIDE cluster A's gameplane-api (and, for the health
// reconciler, gameplane-operator) pods — not from the CI runner's own
// network namespace. `kind get kubeconfig` (no flags) points at
// 127.0.0.1:<host-mapped-port>, which is only valid from the runner itself.
// `kind get kubeconfig --internal` instead names the server by the node
// container's hostname (e.g. https://gameplane-e2e-b-control-plane:6443),
// but that hostname is only resolvable via Docker's embedded DNS — kind
// deliberately strips loopback-pointing nameservers from each node's
// resolv.conf, so cluster A's in-pod CoreDNS forwards upstream and never
// reaches it either.
//
// What DOES work: every kind cluster's nodes attach to the same docker
// bridge network ("kind" by default), so cluster B's control-plane
// container has a real, directly-routable IP address on that bridge that
// cluster A's nodes (and therefore its pods, via the node's own egress
// path) can reach at the network layer. podReachableKubeconfig below takes
// the `--internal` kubeconfig (which already carries the right client
// certificate for cluster-admin auth) and swaps the server host for that
// docker-network IP, skipping server-certificate verification since the
// IP is not guaranteed to be one of the API server certificate's SANs —
// client authentication (the part that actually gates access) is
// unaffected by that flag.
//
// If the second cluster/context isn't present — e.g. iterating locally
// against just the single-cluster harness — the test SKIPS rather than
// faking coverage; see ensureClusterB.
package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/clientcmd"
)

// clusterGVR is the Cluster CRD (cluster-scoped) the API's registrations
// are stored as.
var clusterGVR = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "clusters"}

// clusterBKindName is the kind cluster name the CI job "e2e-multicluster"
// stands up as the second, remote-registered cluster. Overridable via
// GAMEPLANE_E2E_CLUSTER_B for local iteration against a differently-named
// second cluster.
func clusterBKindName() string {
	return getenvOr("GAMEPLANE_E2E_CLUSTER_B", "gameplane-e2e-b")
}

// ensureClusterB connects directly to the second kind cluster's Kubernetes
// API (bypassing the Gameplane API entirely), so the test can assert
// ground truth on each cluster independently in addition to dispatching
// through the control-plane API. It skips the test — not a failure — when
// the second cluster isn't configured or reachable: this dual-cluster
// setup is opt-in infra layered on top of the single-cluster harness, not
// part of the default suite every bucket gets for free.
func ensureClusterB(t *testing.T) (envB *Env, name string) {
	t.Helper()
	name = clusterBKindName()
	envB, err := newEnvForContext("kind-" + name)
	if err != nil {
		t.Skipf("second kind cluster %q not configured (kubeconfig context kind-%s): %v — "+
			"this test needs the e2e-multicluster CI job's dual-cluster setup "+
			"(see the package doc in multicluster_e2e_test.go)", name, name, err)
	}
	if err := envB.ensureCluster(); err != nil {
		t.Skipf("second kind cluster %q not reachable: %v — bring it up with "+
			"`deploy/kind/e2e.sh up %s e2e` before running this test", name, err, name)
	}
	return envB, name
}

// podReachableKubeconfig returns a kubeconfig for the kind cluster named
// clusterName that is dialable from a POD running in a DIFFERENT kind
// cluster — see the package doc above for why neither of `kind`'s own two
// kubeconfig flavors (default, --internal) works as-is for that. It shells
// out to `kind` and `docker`, both already required by deploy/kind/e2e.sh.
func podReachableKubeconfig(t *testing.T, clusterName string) []byte {
	t.Helper()

	raw, err := exec.CommandContext(t.Context(), "kind", "get", "kubeconfig", "--internal", "--name", clusterName).Output()
	if err != nil {
		t.Fatalf("kind get kubeconfig --internal --name %s: %v", clusterName, exitErr(err))
	}

	containerName := clusterName + "-control-plane"
	// Target the "kind" network by name rather than taking the first network
	// in map iteration order: `docker inspect` with a bare {{range .Networks}}
	// returns whichever network Go's (unordered) map iteration visits first,
	// which silently picks the wrong IP on a multi-homed container (e.g. one
	// also attached to the local OCI registry's network from `make dev-up`,
	// or another docker-compose network on a shared runner). Every kind node
	// is guaranteed to be on "kind" (see the package doc above), so name it
	// explicitly.
	ipOut, err := exec.CommandContext(t.Context(), "docker", "inspect", "-f",
		`{{(index .NetworkSettings.Networks "kind").IPAddress}}`, containerName).Output()
	if err != nil {
		t.Fatalf("docker inspect %s: %v", containerName, exitErr(err))
	}
	ip := strings.TrimSpace(string(ipOut))
	if ip == "" {
		t.Fatalf("docker inspect %s: empty IP address on the \"kind\" network", containerName)
	}

	cfg, err := clientcmd.Load(raw)
	if err != nil {
		t.Fatalf("parse internal kubeconfig for %s: %v", clusterName, err)
	}
	for _, c := range cfg.Clusters {
		c.Server = fmt.Sprintf("https://%s:6443", ip)
		// The docker-network IP isn't guaranteed to be a SAN on the API
		// server certificate; skip server-cert verification rather than
		// depend on it. This only weakens verification of the SERVER's
		// identity over a docker-bridge-local hop inside a throwaway CI
		// cluster — the client certificate below (real mTLS auth issued by
		// cluster B's own CA) is what actually gates access, and that is
		// unaffected.
		c.InsecureSkipTLSVerify = true
		c.CertificateAuthority = ""
		c.CertificateAuthorityData = nil
	}
	out, err := clientcmd.Write(*cfg)
	if err != nil {
		t.Fatalf("re-marshal kubeconfig for %s: %v", clusterName, err)
	}
	return out
}

// exitErr enriches an *exec.ExitError with its captured stderr, which
// exec.Command's default Output() error otherwise discards.
func exitErr(err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return fmt.Errorf("%w: %s", err, string(ee.Stderr))
	}
	return err
}

// TestMultiCluster_ClusterDispatchAndScopedRBAC registers a second, real
// kind cluster as a remote target (POST /clusters), creates a GameServer on
// it through cluster A's API via `?cluster=<B>`, and proves four things
// that a single-cluster suite can never actually exercise:
//
//  1. The GameServer lands on cluster B's own Kubernetes API — verified by
//     reading it directly from cluster B, bypassing the Gameplane API — and
//     is genuinely absent from cluster A, not merely filtered from a shared
//     list by the query param.
//  2. A viewer whose only role binding is on cluster "local" (the default
//     CreateUser binding — see api/internal/handlers/users.go's
//     SetClusterRoleBinding(..., scope.DefaultCluster, ...)) is forbidden
//     from reading cluster B's servers: the RBAC cluster dimension actually
//     gates namespaced permissions per target cluster, not just per
//     namespace.
//  3. `?cluster=<unknown>` is rejected as a bad request (400) for any
//     caller, before RBAC or the handler ever sees a namespace/name.
//  4. A missing remote server never falls back to the home namesake,
//     including registry, modpack, and capture routes.
func TestMultiCluster_ClusterDispatchAndScopedRBAC(t *testing.T) {
	t.Parallel()

	envB, clusterBName := ensureClusterB(t)

	clusterID := fmt.Sprintf("e2e-mc-b-%d", time.Now().UnixNano())

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	// The cluster and role fixtures share one per-IP mutation budget across
	// accounts. Honor the limiter's Retry-After before asserting each result.
	admin.retryMutationLimit = true

	// --- Register cluster B as a remote target ------------------------------
	kubeconfig := podReachableKubeconfig(t, clusterBName)
	resp, body, err := admin.Post("/clusters", map[string]string{
		"name":        clusterID,
		"displayName": "E2E cluster B",
		"kubeconfig":  string(kubeconfig),
	})
	if err != nil {
		t.Fatalf("POST /clusters: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /clusters: status=%d body=%s", resp.StatusCode, string(body))
	}
	resp.Body.Close()
	// Registered first (and so, by t.Cleanup's LIFO order, torn down LAST) —
	// the GameServer/GameTemplate cleanups below dispatch through this
	// cluster registration and must run while it still resolves.
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/clusters/" + clusterID)
		if r != nil {
			r.Body.Close()
		}
	})

	// The API's cluster watch (kube.WatchClusters) loads a client for the new
	// Cluster CR asynchronously off an informer Add event; wait for it to
	// become healthy before dispatching anything to it. Discovery includes
	// persisted registrations before a client loads, so presence alone no
	// longer proves that the registry is ready.
	envInstance.Eventually(t, 60*time.Second, func() (bool, string) {
		resp, body, err := admin.Get("/clusters")
		if err != nil {
			return false, err.Error()
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return false, fmt.Sprintf("GET /clusters: status=%d body=%s", resp.StatusCode, string(body))
		}
		var discovery struct {
			Items []struct {
				Name  string `json:"name"`
				Phase string `json:"phase"`
			} `json:"items"`
		}
		if err := json.Unmarshal(body, &discovery); err != nil {
			return false, err.Error()
		}
		for _, item := range discovery.Items {
			if item.Name == clusterID && item.Phase == "Healthy" {
				return true, ""
			}
		}
		return false, "cluster not yet healthy: " + string(body)
	})

	const ns = "gameplane-games"

	// Namespace operations and cluster-scoped templates use distinct grants.
	workloadRole := fmt.Sprintf("mc-workload-%d", time.Now().UnixNano())
	templateRole := fmt.Sprintf("mc-templates-%d", time.Now().UnixNano())
	createE2EWorkloadRole(t, admin, workloadRole, clusterID, ns, []string{"servers:read", "servers:write", "servers:console", "captures:manage"})
	createE2EWorkloadRole(t, admin, templateRole, clusterID, "*", []string{"templates:read", "templates:write", "templates:admin"})
	opUsername, opPassword, opID := envInstance.CreateUser(t, admin, "operator", "e2e-mc-operator")
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/users/" + opID)
		if r != nil {
			r.Body.Close()
		}
	})
	assignE2EWorkloadRole(t, admin, opID, workloadRole, clusterID, ns)
	assignE2EWorkloadRole(t, admin, opID, templateRole, clusterID, "*")
	// Log in with both grants in place. An existing session would pick up
	// the bindings on its next request.
	operatorClient := envInstance.cleanupAPIClient(t, opUsername, opPassword)
	operatorClient.retryMutationLimit = true

	// A primary administrator can inspect the remote template catalog at cutover.
	checkedWorkloadRequest(t, admin, http.MethodGet, "/templates?cluster="+clusterID, nil, http.StatusOK)
	// --- Create a GameTemplate + GameServer directly on cluster B -----------
	tmplName := fmt.Sprintf("e2e-mc-tmpl-%d", time.Now().UnixNano())
	resp, body, err = operatorClient.Post("/templates?cluster="+clusterID, map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": tmplName},
		"spec": map[string]any{
			"displayName": "E2E busybox (cluster B)",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "echo remote-stream-start; export STREAM_SITE=remote; exec sh"},
			"consoleMode": "pty",
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
		},
	})
	if err != nil {
		t.Fatalf("POST /templates?cluster=%s: %v", clusterID, err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /templates?cluster=%s: status=%d body=%s", clusterID, resp.StatusCode, string(body))
	}
	resp.Body.Close()
	t.Cleanup(func() {
		r, _, _ := operatorClient.Delete("/templates/" + tmplName + "?cluster=" + clusterID)
		if r != nil {
			r.Body.Close()
		}
	})
	gsName := fmt.Sprintf("e2e-mc-gs-%d", time.Now().UnixNano())
	resp, body, err = operatorClient.Post("/servers?cluster="+clusterID, map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": gsName, "namespace": ns},
		"spec":       map[string]any{"templateRef": map[string]any{"name": tmplName}},
	})
	if err != nil {
		t.Fatalf("POST /servers?cluster=%s: %v", clusterID, err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /servers?cluster=%s: status=%d body=%s", clusterID, resp.StatusCode, string(body))
	}
	resp.Body.Close()

	// --- Ground truth: read each cluster's own Kubernetes API directly,  ----
	// --- entirely bypassing the Gameplane API.                           ----
	remoteServers := envB.Dyn.Resource(gameServerGVR).Namespace(ns)
	remoteGS, err := remoteServers.Get(t.Context(), gsName, metav1.GetOptions{})
	if err != nil || remoteGS.GetUID() == "" || remoteGS.GetDeletionTimestamp() != nil {
		t.Fatalf("gameserver %s/%s not found directly on cluster B: %v", ns, gsName, err)
	}
	selected := *operatorClient
	selected.serverUID = string(remoteGS.GetUID())
	deletePath := "/servers/" + gsName + "?cluster=" + clusterID
	deleted := false
	t.Cleanup(func() {
		if !deleted {
			r, _, _ := selected.Delete(deletePath)
			if r != nil {
				r.Body.Close()
			}
		}
	})
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).
		Get(context.Background(), gsName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("gameserver %s/%s unexpectedly reachable directly on cluster A (err=%v)", ns, gsName, err)
	}

	// --- Through the API: cluster=B lists it, the default cluster doesn't --
	// Exercise the operator's verified namespace binding on the listing.
	resp, body, err = operatorClient.Get("/servers?cluster=" + clusterID)
	if err != nil {
		t.Fatalf("GET /servers?cluster=%s: %v", clusterID, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /servers?cluster=%s: status=%d body=%s", clusterID, resp.StatusCode, string(body))
	}
	if !strings.Contains(string(body), gsName) {
		t.Errorf("GET /servers?cluster=%s: expected %s in listing, got %s", clusterID, gsName, string(body))
	}
	resp.Body.Close()

	resp, body, err = admin.Get("/servers")
	if err != nil {
		t.Fatalf("GET /servers (default cluster): %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /servers (default cluster): status=%d body=%s", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), gsName) {
		t.Errorf("GET /servers (default cluster): cluster-B server %s leaked into the local listing: %s",
			gsName, string(body))
	}
	resp.Body.Close()

	// Also create a same-named local server with distinguishable output.
	// Streaming must use B's API URL AND credentials, not the local namesake.
	exerciseMultiClusterStreams(t, envB, operatorClient, clusterID, tmplName, gsName)

	// --- RBAC: a viewer bound only to "local" cannot see cluster B's server -
	viewerName, viewerPW, viewerID := envInstance.CreateUser(t, admin, "viewer", "e2e-mc-viewer")
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/users/" + viewerID)
		if r != nil {
			r.Body.Close()
		}
	})
	viewer := envInstance.APIClient(t, viewerName, viewerPW)
	viewer.retryMutationLimit = true
	defer viewer.Close()

	// Establish that the local viewer session can read its home collection.
	resp, body, err = viewer.Get("/servers")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer GET /servers (default cluster): status=%v err=%v body=%s", resp, err, string(body))
	}
	resp.Body.Close()

	resp, body, err = viewer.Get("/servers?cluster=" + clusterID)
	if err != nil {
		t.Fatalf("viewer GET /servers?cluster=%s: %v", clusterID, err)
	}
	var visible struct {
		Items []json.RawMessage `json:"items"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &visible) != nil || visible.Items == nil || len(visible.Items) != 0 {
		t.Errorf("viewer saw an unassigned remote collection: status=%d body=%s", resp.StatusCode, body)
	}
	resp.Body.Close()
	checkHiddenCollections(t, clusterID, "e2e-mc-does-not-exist", func(path string) (int, []byte) {
		resp, body, err := viewer.Get(path)
		if err != nil {
			t.Fatalf("viewer GET %s: %v", path, err)
		}
		resp.Body.Close()
		return resp.StatusCode, body
	})

	for _, route := range []string{"logs/pod", "console-pty"} {
		resp, body, err := viewer.Get("/ws/servers/" + gsName + "/" + route + "?cluster=" + clusterID)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("local viewer remote %s: status=%d body=%s", route, resp.StatusCode, body)
		}
	}

	// Promote the same account to Administrator on the home namespace. Its
	// same-named local server is genuinely readable with control access, but
	// neither that authority nor its file duties follow the name across sites.
	localAdmin := fmt.Sprintf("mc-local-admin-%d", time.Now().UnixNano())
	createE2EWorkloadRole(t, admin, localAdmin, "local", ns, nil, "administrator")
	assignE2EWorkloadRole(t, admin, viewerID, localAdmin, "local", ns)
	localAccess := checkedWorkloadRequest(t, viewer, http.MethodGet, "/servers/"+gsName+"/access?namespace="+ns, nil, http.StatusOK)
	var localControls struct {
		CanControl bool `json:"canControl"`
	}
	if err := json.Unmarshal(localAccess, &localControls); err != nil || !localControls.CanControl {
		t.Fatalf("local Administrator control grant missing: %s (%v)", localAccess, err)
	}
	remoteQuery := "?cluster=" + clusterID + "&namespace=" + ns
	checkHiddenRemoteNamesake(t, envB, admin, viewer, clusterID, ns, gsName)
	checkedWorkloadRequest(t, viewer, http.MethodGet, "/servers/"+gsName+"/files/list"+remoteQuery+"&path=/", nil, http.StatusNotFound)
	checkedWorkloadRequest(t, viewer, http.MethodGet, "/servers/"+gsName+"/files/read"+remoteQuery+"&path=/server.properties", nil, http.StatusNotFound)

	// An administrator can distinguish an unregistered cluster.
	resp, body, err = admin.Get("/servers?cluster=e2e-mc-does-not-exist")
	if err != nil {
		t.Fatalf("admin GET /servers?cluster=<unknown>: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("admin GET /servers?cluster=<unknown>: status=%d want=%d body=%s",
			resp.StatusCode, http.StatusBadRequest, string(body))
	}

	checkMissingRemoteTargetsDoNotReachHome(t, admin, clusterID, workloadRole)
	t.Run("installed-upload-authority", func(t *testing.T) {
		checkInstalledUpload(t, admin, viewer, viewerID, clusterID)
	})

	// One UID-pinned request must remove B's server, leaving A's namesake.
	checkedWorkloadRequest(t, &selected, http.MethodDelete, deletePath, nil, http.StatusNoContent)
	deleted = true
	live, err := remoteServers.Get(t.Context(), gsName, metav1.GetOptions{})
	if !apierrors.IsNotFound(err) && (err != nil || live.GetUID() != remoteGS.GetUID() || live.GetDeletionTimestamp() == nil) {
		t.Fatalf("remote server %s was not deleted or marked for deletion: %v", gsName, err)
	}
	home, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(t.Context(), gsName, metav1.GetOptions{})
	if err != nil || home.GetDeletionTimestamp() != nil {
		t.Fatalf("remote deletion affected the home server %s: %v", gsName, err)
	}
	// Last, because it removes cluster B's registration.
	checkClusterRemoval(t, admin, operatorClient, clusterID, tmplName)
}

// Prove there really is data behind the denied selectors. The local role
// covers an identically named live pod, but not the paired cluster's pod
// or the recovery policy attached to that remote GameServer UID.
func checkHiddenRemoteNamesake(t *testing.T, remote *Env, admin, viewer *APIClient, cluster, ns, name string) {
	t.Helper()
	query := "?cluster=" + cluster + "&namespace=" + ns
	get := func(path string, status int) []byte {
		t.Helper()
		return checkedWorkloadRequest(t, viewer, http.MethodGet, path+query, nil, status)
	}
	for _, suffix := range []string{"", "/access", "/pods", "/events", "/status", "/players", "/logs/history", "/logs/download", "/logs/pod/tail", "/logs/pod/history"} {
		get("/servers/"+name+suffix, http.StatusNotFound)
	}
	for _, suffix := range []string{"logs", "logs/pod", "console", "console-pty"} {
		get("/ws/servers/"+name+"/"+suffix, http.StatusNotFound)
	}
	for _, path := range []string{"/pods", "/pods/" + name + "-0", "/kube-events"} {
		get(path, http.StatusForbidden)
	}
	assertHiddenEventScope(t, viewer, cluster, ns)
	server, err := remote.Dyn.Resource(gameServerGVR).Namespace(ns).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	schedule := name + "-paused"
	schedules := remote.Dyn.Resource(backupScheduleGVR).Namespace(ns)
	created, err := schedules.Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "BackupSchedule",
		"metadata": map[string]any{"name": schedule, "namespace": ns, "annotations": map[string]any{"gameplane.local/access-server-uid": string(server.GetUID())}},
		"spec":     map[string]any{"strategy": "volume-snapshot", "schedule": "0 2 * * *", "suspend": true, "serverRef": map[string]any{"name": name}},
	}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		uid := created.GetUID()
		if err := schedules.Delete(t.Context(), schedule, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("clean up paused schedule: %v", err)
		}
	}()
	detail := "/schedules/" + schedule
	raw := checkedWorkloadRequest(t, admin, http.MethodGet, detail+query, nil, http.StatusOK)
	var visible struct{ AccessTarget struct{ UID string } }
	if err := json.Unmarshal(raw, &visible); err != nil || visible.AccessTarget.UID != string(server.GetUID()) {
		t.Fatalf("wrong schedule parent: %s (%v)", raw, err)
	}
	if denied := get(detail, http.StatusNotFound); strings.Contains(string(denied), string(server.GetUID())) {
		t.Fatal("hidden schedule disclosed its parent UID")
	}
	for _, collection := range []string{"/servers", "/schedules", "/restores", "/backups", "/fleet/servers", "/fleet/schedules", "/fleet/backups", "/fleet/restores"} {
		raw := get(collection, http.StatusOK)
		var projected struct{ Items []json.RawMessage }
		if err := json.Unmarshal(raw, &projected); err != nil || projected.Items == nil || len(projected.Items) > 0 || strings.Contains(string(raw), name) {
			t.Fatalf("unexpected remote collection %s: %s (%v)", collection, raw, err)
		}
	}
}

// The registry, modpack, and capture routes now resolve the selected cluster.
// A name present only at home must return 404 remotely, leave the local server
// unchanged, and preserve the capture denial audit. Successful remote operations
// are exercised separately by TestMultiCluster_GatewayParity.
func checkMissingRemoteTargetsDoNotReachHome(t *testing.T, admin *APIClient, clusterID, role string) {
	t.Helper()
	const (
		ns          = "gameplane-games"
		modpackEnv  = "E2E_MC_MODPACK"
		captureID   = "e2e-mc-capture"
		notFoundWhy = "server_not_found"
	)
	ctx := context.Background()

	// --- A home-cluster template with an env-mode modpack provider, and a --
	// --- home-cluster GameServer that uses it (created directly on A). ------
	homeTmpl := fmt.Sprintf("e2e-mc-home-tmpl-%d", time.Now().UnixNano())
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": homeTmpl},
		"spec": map[string]any{
			"displayName": "E2E busybox (home cluster)",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "sleep 100000"},
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
			"capabilities": map[string]any{
				"mods": map[string]any{
					"path": "mods",
					"registry": map[string]any{
						"providers": []any{
							map[string]any{
								"provider": "modrinth",
								"modpacks": map[string]any{"refEnv": modpackEnv},
							},
						},
					},
				},
			},
		},
	}}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).Create(ctx, tmpl, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create home template %s: %v", homeTmpl, err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameTemplateGVR).Delete(context.Background(), homeTmpl, metav1.DeleteOptions{})
	})

	homeGS := fmt.Sprintf("e2e-mc-home-gs-%d", time.Now().UnixNano())
	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": homeGS, "namespace": ns},
		"spec":       map[string]any{"templateRef": map[string]any{"name": homeTmpl}},
	}}
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Create(ctx, gs, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create home gameserver %s/%s: %v", ns, homeGS, err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Delete(context.Background(), homeGS, metav1.DeleteOptions{})
	})

	// The primary viewer can read the home server. The workload role adds
	// write rights in this namespace on the verified remote registration.
	remoteName, remotePW, remoteID := envInstance.CreateUser(t, admin, "viewer", "e2e-mc-remote-writer")
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/users/" + remoteID)
		if r != nil {
			r.Body.Close()
		}
	})
	assignE2EWorkloadRole(t, admin, remoteID, role, clusterID, ns)
	remoteWriter := envInstance.APIClient(t, remoteName, remotePW)
	remoteWriter.retryMutationLimit = true
	defer remoteWriter.Close()

	// Sanity: without a selector the request targets the home cluster, where
	// this user can't write, so RBAC refuses it.
	resp, body, err := remoteWriter.Post("/servers/"+homeGS+"/modpack", map[string]any{"ref": "e2e-pack"})
	if err != nil {
		t.Fatalf("POST /servers/%s/modpack (home): %v", homeGS, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("POST /servers/%s/modpack (home): status=%d want=%d body=%s",
			homeGS, resp.StatusCode, http.StatusForbidden, string(body))
	}

	// The remote cluster has no such name: never resolve its home namesake.
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/servers/" + homeGS + "/mods/registry/providers?cluster=" + clusterID, nil},
		{http.MethodPost, "/servers/" + homeGS + "/modpack?cluster=" + clusterID, map[string]any{"ref": "e2e-pack"}},
		{http.MethodGet, "/servers/" + homeGS + ":capture-file?id=" + captureID + "&cluster=" + clusterID, nil},
	} {
		resp, body, err := remoteWriter.Do(c.method, c.path, c.body)
		if err != nil {
			t.Fatalf("%s %s: %v", c.method, c.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s: status=%d want=%d body=%s", c.method, c.path, resp.StatusCode, http.StatusNotFound, string(body))
		}
	}

	// Ground truth on the home cluster: the GameServer's env is unchanged.
	live, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(ctx, homeGS, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get home gameserver %s/%s: %v", ns, homeGS, err)
	}
	env, _, _ := unstructured.NestedSlice(live.Object, "spec", "env")
	for _, e := range env {
		if m, ok := e.(map[string]any); ok && m["name"] == modpackEnv {
			t.Errorf("home gameserver %s/%s spec.env gained %s: %v", ns, homeGS, modpackEnv, env)
		}
	}
	if mp, found, _ := unstructured.NestedMap(live.Object, "spec", "modpack"); found {
		t.Errorf("home gameserver %s/%s gained spec.modpack: %v", ns, homeGS, mp)
	}

	// The capture download outcome is audited with its reason.
	resp, body, err = admin.Get("/admin/audit?limit=500")
	if err != nil {
		t.Fatalf("GET /admin/audit: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/audit: status=%d body=%s", resp.StatusCode, string(body))
	}
	var events []struct {
		Target string `json:"target"`
		Status int    `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(body, &events); err != nil {
		t.Fatalf("decode /admin/audit: %v", err)
	}
	target := homeGS + ":" + captureID
	found := false
	for _, e := range events {
		if e.Target != target {
			continue
		}
		found = true
		if e.Reason != notFoundWhy || e.Status != http.StatusNotFound {
			t.Errorf("audit row for %s: reason=%q status=%d, want reason=%q status=%d",
				target, e.Reason, e.Status, notFoundWhy, http.StatusNotFound)
		}
	}
	if !found {
		t.Errorf("no audit row for capture download target %s", target)
	}
	// Cluster enrollment and credential issuance remain central-only operations.
	for _, path := range []string{"/cluster/nodes:join", "/cluster/kubeconfig"} {
		response, raw, err := admin.Post(path+"?cluster="+clusterID, map[string]any{})
		if err != nil {
			t.Fatalf("central-only %s: %v", path, err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusNotImplemented {
			t.Errorf("central-only %s: status=%d body=%s", path, response.StatusCode, raw)
		}
	}
}

// checkClusterRemoval removes cluster B's registration over HTTP and checks
// what cluster removal does and does not touch: the registration stops
// resolving at once, the kubeconfig Secret the API created goes with it, and
// a Secret the API did not create stays in place when a Cluster that names
// it is removed.
func checkClusterRemoval(t *testing.T, admin, operatorClient *APIClient, clusterID, tmplName string) {
	t.Helper()
	ctx := context.Background()

	// Delete the remote template while the registration still resolves.
	// It is refused until cluster B's operator has seen its last server go.
	var resp *http.Response
	var body []byte
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		var err error
		resp, body, err = operatorClient.Delete("/templates/" + tmplName + "?cluster=" + clusterID)
		if err != nil {
			t.Fatalf("DELETE /templates/%s?cluster=%s: %v", tmplName, clusterID, err)
		}
		resp.Body.Close()
		return resp.StatusCode != http.StatusUnprocessableEntity, string(body)
	})
	if resp.StatusCode >= 300 {
		t.Fatalf("DELETE /templates/%s?cluster=%s: status=%d body=%s", tmplName, clusterID, resp.StatusCode, string(body))
	}

	// --- Removing the API-created registration ------------------------------
	resp, body, err := admin.Delete("/clusters/" + clusterID)
	if err != nil {
		t.Fatalf("DELETE /clusters/%s: %v", clusterID, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /clusters/%s: status=%d body=%s", clusterID, resp.StatusCode, string(body))
	}

	// The registration stops resolving right away: a removed cluster is
	// an unknown cluster (400), with no wait for the API's cluster watch.
	resp, body, err = admin.Get("/servers?cluster=" + clusterID)
	if err != nil {
		t.Fatalf("GET /servers?cluster=%s after removal: %v", clusterID, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("GET /servers?cluster=%s after removal: status=%d want=%d body=%s",
			clusterID, resp.StatusCode, http.StatusBadRequest, string(body))
	}

	// The kubeconfig Secret POST /clusters created is removed with it.
	apiSecret := "cluster-" + clusterID + "-kubeconfig"
	if _, err := envInstance.K8s.CoreV1().Secrets(credentialsNS).Get(ctx, apiSecret, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("secret %s/%s still present after DELETE /clusters/%s (err=%v)", credentialsNS, apiSecret, clusterID, err)
	}

	// --- Removing a registration made with kubectl --------------------------
	// A Cluster applied directly (docs/install.md Path 1) names a Secret the
	// API did not create. Removing the Cluster over HTTP leaves that Secret
	// in place, labelled as a kubeconfig or not.
	cases := []struct {
		name   string
		labels map[string]string
	}{
		{name: "unlabelled", labels: nil},
		{name: "kubeconfig-label", labels: map[string]string{"gameplane.local/cluster-kubeconfig": "true"}},
	}
	for _, tc := range cases {
		suffix := fmt.Sprintf("%s-%d", tc.name, time.Now().UnixNano())
		secretName := "e2e-mc-keep-" + suffix
		crName := "e2e-mc-ref-" + suffix

		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: credentialsNS, Labels: tc.labels},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{"kubeconfig": []byte("not-a-kubeconfig")},
		}
		if _, err := envInstance.K8s.CoreV1().Secrets(credentialsNS).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			t.Fatalf("%s: create secret %s/%s: %v", tc.name, credentialsNS, secretName, err)
		}
		t.Cleanup(func() {
			_ = envInstance.K8s.CoreV1().Secrets(credentialsNS).Delete(context.Background(), secretName, metav1.DeleteOptions{})
		})

		cr := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1",
			"kind":       "Cluster",
			"metadata":   map[string]any{"name": crName},
			"spec": map[string]any{
				"displayName":      "E2E kubectl-applied cluster",
				"kubeconfigSecret": map[string]any{"name": secretName, "key": "kubeconfig"},
			},
		}}
		if _, err := envInstance.Dyn.Resource(clusterGVR).Create(ctx, cr, metav1.CreateOptions{}); err != nil {
			t.Fatalf("%s: create Cluster %s: %v", tc.name, crName, err)
		}
		t.Cleanup(func() {
			_ = envInstance.Dyn.Resource(clusterGVR).Delete(context.Background(), crName, metav1.DeleteOptions{})
		})

		resp, body, err := admin.Delete("/clusters/" + crName)
		if err != nil {
			t.Fatalf("%s: DELETE /clusters/%s: %v", tc.name, crName, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("%s: DELETE /clusters/%s: status=%d body=%s", tc.name, crName, resp.StatusCode, string(body))
		}
		if _, err := envInstance.Dyn.Resource(clusterGVR).Get(ctx, crName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("%s: Cluster %s still present after DELETE /clusters/%s (err=%v)", tc.name, crName, crName, err)
		}
		if _, err := envInstance.K8s.CoreV1().Secrets(credentialsNS).Get(ctx, secretName, metav1.GetOptions{}); err != nil {
			t.Errorf("%s: secret %s/%s was removed with Cluster %s: %v", tc.name, credentialsNS, secretName, crName, err)
		}
	}
}

// This runs inside the existing multicluster bucket test to share cluster
// registration and sessions rather than consume extra login-rate budget.
func exerciseMultiClusterStreams(t *testing.T, envB *Env, remote *APIClient, clusterID, templateName, serverName string) {
	t.Helper()
	const ns = "gameplane-games"
	ctx := t.Context()
	tmpl, err := envB.Dyn.Resource(gameTemplateGVR).Get(ctx, templateName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tmpl.SetResourceVersion("")
	tmpl.SetUID("")
	tmpl.SetManagedFields(nil)
	tmpl.SetCreationTimestamp(metav1.Time{})
	tmpl.Object["spec"].(map[string]any)["command"] = []any{"sh", "-c", "echo local-stream-start; export STREAM_SITE=local; exec sh"}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).Create(ctx, tmpl, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameTemplateGVR).Delete(context.Background(), templateName, metav1.DeleteOptions{})
	})
	applyBusyboxGameServer(t, ns, serverName, templateName)
	for _, env := range []*Env{envInstance, envB} {
		env.Eventually(t, 3*time.Minute, func() (bool, string) {
			pod, err := env.K8s.CoreV1().Pods(ns).Get(ctx, serverName+"-0", metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			for _, c := range pod.Status.ContainerStatuses {
				if c.Name == "game" && c.Ready {
					return true, ""
				}
			}
			return false, "game container not ready"
		})
	}
	for _, route := range []string{"logs/pod?from=end", "logs/pod?from=start", "console-pty?"} {
		conn, stop := dialAuthedWS(t, remote, "/ws/servers/"+serverName+"/"+route+"&cluster="+clusterID)
		func() {
			defer stop()
			readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			want := "remote-stream-start"
			if strings.HasPrefix(route, "console") {
				// The expected remote value is not in the input; seeing terminal echo
				// alone cannot falsely satisfy the assertion.
				command := "printf 'SITE:%s\\n' \"$STREAM_SITE\"\n"
				envelope, err := json.Marshal(ptyEnvelope{Kind: "stdin", Body: base64.StdEncoding.EncodeToString([]byte(command))})
				if err != nil {
					t.Fatal(err)
				}
				if err := conn.Write(readCtx, websocket.MessageText, envelope); err != nil {
					t.Fatal(err)
				}
				want = "SITE:remote"
			}
			var output strings.Builder
			for {
				_, frame, err := conn.Read(readCtx)
				if err != nil {
					t.Fatalf("remote %s without marker: %v; output=%q", route, err, output.String())
				}
				if strings.HasPrefix(route, "console") {
					var envelope ptyEnvelope
					if err := json.Unmarshal(frame, &envelope); err != nil {
						t.Fatal(err)
					}
					if envelope.Kind == "err" {
						t.Fatalf("remote attach error: %s", envelope.Body)
					}
					raw, err := base64.StdEncoding.DecodeString(envelope.Body)
					if err != nil {
						t.Fatal(err)
					}
					output.Write(raw)
				} else {
					output.Write(frame)
				}
				if strings.Contains(output.String(), "local-stream-start") || strings.Contains(output.String(), "SITE:local") {
					t.Fatalf("remote stream reached local namesake: %s", output.String())
				}
				if strings.Contains(output.String(), want) {
					break
				}
			}
		}()
	}
}
