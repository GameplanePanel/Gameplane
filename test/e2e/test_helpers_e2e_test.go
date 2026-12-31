//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// GVRs for the Gameplane CRDs the new tests touch. The existing
// gameserver_e2e_test.go owns gameTemplateGVR and gameServerGVR; we
// extend the set here.
var (
	backupGVR         = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "backups"}
	backupScheduleGVR = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "backupschedules"}
	restoreGVR        = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "restores"}
	moduleGVR         = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "modules"}
	moduleSourceGVR   = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "modulesources"}
)

// Only the creator owns cleanup. A second user of a shared test fixture
// must leave the original resource in place when that subtest ends.
func applyBusyboxResource(t *testing.T, resources dynamic.ResourceInterface, obj *unstructured.Unstructured) {
	t.Helper()
	created, err := resources.Create(t.Context(), obj, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return
	}
	if err != nil {
		t.Fatalf("create %s %s: %v", obj.GetKind(), obj.GetName(), err)
	}
	cleanupCreatedCR(t.Context(), t, resources, obj.GetName(), created.GetUID())
}

func applyBusyboxTemplate(t *testing.T, tmplName string) {
	t.Helper()
	applyBusyboxResource(t, envInstance.Dyn.Resource(gameTemplateGVR), newBusyboxTemplate(tmplName))
}

func newBusyboxTemplate(tmplName string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": tmplName},
		"spec": map[string]any{
			"displayName": "E2E busybox (" + tmplName + ")",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "sleep 100000"},
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
		},
	}}
}

// applyBusyboxGameServer creates a namespaced GameServer pointing at
// tmplName. Caller is responsible for asserting whatever it cares
// about (PVC, StatefulSet, status). Cleanup is registered on t.
func applyBusyboxGameServer(t *testing.T, ns, gsName, tmplName string) {
	t.Helper()
	applyBusyboxGameServerSpec(t, ns, gsName, tmplName, false)
}

// applyBusyboxGameServerWithCapture is applyBusyboxGameServer but with
// spec.capture.enabled=true set at creation time. Tests exercising capture
// opt in via the spec at creation, so the sidecar is injected on the first
// reconcile, rather than flipping the flag post-creation through the
// :capture-enable route — see TestGameServer_NetworkCaptureStartStopDownload.
func applyBusyboxGameServerWithCapture(t *testing.T, ns, gsName, tmplName string) {
	t.Helper()
	applyBusyboxGameServerSpec(t, ns, gsName, tmplName, true)
}

func applyBusyboxGameServerSpec(t *testing.T, ns, gsName, tmplName string, captureEnabled bool) {
	t.Helper()
	spec := map[string]any{
		"templateRef": map[string]any{"name": tmplName},
	}
	if captureEnabled {
		spec["capture"] = map[string]any{"enabled": true}
	}
	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": gsName, "namespace": ns},
		"spec":       spec,
	}}
	applyBusyboxResource(t, envInstance.Dyn.Resource(gameServerGVR).Namespace(ns), gs)
}

// waitPVCBound polls until the PVC reaches Bound (or timeout). The
// kind default storage class binds on first claim, so this typically
// resolves within ~10s of the StatefulSet pod being scheduled.
func waitPVCBound(t *testing.T, ns, pvcName string, timeout time.Duration) {
	t.Helper()
	ctx := context.Background()
	envInstance.Eventually(t, timeout, func() (bool, string) {
		pvc, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(ns).
			Get(ctx, pvcName, metav1.GetOptions{})
		if err != nil {
			return false, "get pvc: " + err.Error()
		}
		if pvc.Status.Phase == "Bound" {
			return true, ""
		}
		return false, "pvc " + pvcName + " phase=" + string(pvc.Status.Phase)
	})
}

// createBackup applies a Backup CR and registers cleanup on t. The
// caller chooses the Backup name explicitly so a parent test can refer
// to it in subsequent assertions (e.g. matching a Restore.spec.backupRef).
//
// The repoSecretName/repoKey pair must already exist in ns — typically
// the e2e-restic-creds Secret installed by fixtures/backup-restic-secret.yaml.
func createBackup(t *testing.T, ns, name, gsName, repoSecretName, repoKey string) *unstructured.Unstructured {
	t.Helper()
	return createBackupAt(t, envInstance, ns, name, gsName, repoSecretName, repoKey)
}

func createBackupAt(t *testing.T, env *Env, ns, name, gsName, repoSecretName, repoKey string) *unstructured.Unstructured {
	t.Helper()
	ctx := t.Context()
	bk := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "Backup",
		"metadata":   map[string]any{"name": name, "namespace": ns},
		"spec": map[string]any{
			"serverRef": map[string]any{"name": gsName},
			"repoRef":   map[string]any{"name": repoSecretName, "key": repoKey},
			"strategy":  "restic-snapshot",
			"quiesce":   false,
		},
	}}
	backups := env.Dyn.Resource(backupGVR).Namespace(ns)
	created, err := backups.Create(ctx, bk, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create backup %s/%s: %v", ns, name, err)
	}
	cleanupCreatedCR(ctx, t, backups, name, created.GetUID())
	return created
}

// Cleanup must come from a successful creation receipt, never a name lookup
// that may already point to a successor.
func trackCreatedResource(t *testing.T, resources dynamic.ResourceInterface, ns, name string, body []byte) types.UID {
	t.Helper()
	var obj metav1.PartialObjectMetadata
	if err := json.Unmarshal(body, &obj); err != nil || obj.Name != name || obj.Namespace != ns ||
		obj.UID == "" || obj.DeletionTimestamp != nil {
		t.Fatalf("missing or mismatched creation receipt for %s/%s: %v", ns, name, err)
	}
	cleanupCreatedCR(t.Context(), t, resources, name, obj.UID)
	return obj.UID
}

// cleanupCreatedCR cannot delete a same-name successor, including after
// a test has already deleted the original through the public API.
func cleanupCreatedCR(parent context.Context, t *testing.T, resources dynamic.ResourceInterface, name string, uid types.UID) {
	t.Helper()
	if uid == "" {
		t.Fatalf("created %s without a UID", name)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
		defer cancel()
		opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}
		err := resources.Delete(ctx, name, opts)
		if templateInUse(err) {
			// Another test's server, or one that is still going, uses it.
			t.Logf("left template %s in place: %v", name, err)
			return
		}
		if err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("delete %s (%s): %v", name, uid, err)
		}
	})
}

// templateInUse reports the refusal to delete a GameTemplate a server uses.
func templateInUse(err error) bool {
	return apierrors.IsInvalid(err) && strings.Contains(err.Error(), "template-in-use.")
}

// createRestore applies a Restore CR and registers cleanup on t.
func createRestore(t *testing.T, ns, name, gsName, backupName string) *unstructured.Unstructured {
	t.Helper()
	return createRestoreContext(t.Context(), t, ns, name, gsName, backupName)
}

func createRestoreContext(ctx context.Context, t *testing.T, ns, name, gsName, backupName string) *unstructured.Unstructured {
	t.Helper()
	rs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "Restore",
		"metadata":   map[string]any{"name": name, "namespace": ns},
		"spec": map[string]any{
			"backupRef": map[string]any{"name": backupName},
			"serverRef": map[string]any{"name": gsName},
		},
	}}
	restores := envInstance.Dyn.Resource(restoreGVR).Namespace(ns)
	created, err := restores.Create(ctx, rs, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create restore %s/%s: %v", ns, name, err)
	}
	cleanupCreatedCR(ctx, t, restores, name, created.GetUID())
	return created
}

// waitBackupSucceeded polls until the Backup reaches phase=Succeeded and
// returns the resolved snapshotID. Fails the test on timeout or on a
// terminal Failed phase.
func waitBackupSucceeded(t *testing.T, ns, name string, timeout time.Duration) string {
	t.Helper()
	return waitBackupSucceededContext(context.Background(), t, ns, name, timeout)
}

func waitBackupSucceededContext(ctx context.Context, t *testing.T, ns, name string, timeout time.Duration) string {
	t.Helper()
	return waitBackupSucceededAt(ctx, t, envInstance, ns, name, timeout)
}

func waitBackupSucceededAt(ctx context.Context, t *testing.T, env *Env, ns, name string, timeout time.Duration) string {
	t.Helper()
	var snapshotID string
	env.Eventually(t, timeout, func() (bool, string) {
		got, err := env.Dyn.Resource(backupGVR).Namespace(ns).
			Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, "get backup: " + err.Error()
		}
		phase, _, _ := unstructured.NestedString(got.Object, "status", "phase")
		switch phase {
		case "Succeeded":
			snapshotID, _, _ = unstructured.NestedString(got.Object, "status", "snapshotID")
			if snapshotID == "" {
				return false, "phase=Succeeded but snapshotID empty"
			}
			return true, ""
		case "Failed":
			msg, _, _ := unstructured.NestedString(got.Object, "status", "message")
			t.Fatalf("backup %s/%s failed: %s", ns, name, msg)
			return false, ""
		default:
			return false, "phase=" + phase
		}
	})
	return snapshotID
}

// waitRestoreSucceeded polls until the Restore reaches phase=Succeeded.
// Fails the test on timeout or on a terminal Failed phase.
func waitRestoreSucceeded(t *testing.T, ns, name string, timeout time.Duration) {
	t.Helper()
	waitRestoreSucceededContext(context.Background(), t, ns, name, timeout)
}

func waitRestoreSucceededContext(ctx context.Context, t *testing.T, ns, name string, timeout time.Duration) {
	t.Helper()
	envInstance.Eventually(t, timeout, func() (bool, string) {
		got, err := envInstance.Dyn.Resource(restoreGVR).Namespace(ns).
			Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, "get restore: " + err.Error()
		}
		phase, _, _ := unstructured.NestedString(got.Object, "status", "phase")
		switch phase {
		case "Succeeded":
			return true, ""
		case "Failed":
			msg, _, _ := unstructured.NestedString(got.Object, "status", "message")
			t.Fatalf("restore %s/%s failed: %s", ns, name, msg)
			return false, ""
		default:
			return false, "phase=" + phase
		}
	})
}

// waitStatefulSetReplicas polls until ss.Spec.Replicas equals want.
func waitStatefulSetReplicas(t *testing.T, ns, name string, want int32, timeout time.Duration) {
	t.Helper()
	ctx := context.Background()
	envInstance.Eventually(t, timeout, func() (bool, string) {
		ss, err := envInstance.K8s.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, "get ss: " + err.Error()
		}
		if ss.Spec.Replicas != nil && *ss.Spec.Replicas == want {
			return true, ""
		}
		got := int32(-1)
		if ss.Spec.Replicas != nil {
			got = *ss.Spec.Replicas
		}
		return false, "want replicas=" + itoa(int(want)) + " got=" + itoa(int(got))
	})
}

// applyBusyboxPTYTemplate creates (or reuses) a cluster-scoped GameTemplate
// with consoleMode=pty and command=["sh"]. The operator surfaces this as
// tty=true + stdin=true on the game container, which is what /ws/servers/
// {name}/console-pty needs to attach over the K8s pod-attach API.
//
// Distinct from applyBusyboxTemplate so the existing tests keep their
// "sleep forever" command — a /bin/sh entrypoint exits immediately under
// non-PTY mode (no controlling tty), which would crashloop the pod.
func applyBusyboxPTYTemplate(t *testing.T, tmplName string) {
	t.Helper()
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": tmplName},
		"spec": map[string]any{
			"displayName": "E2E busybox PTY (" + tmplName + ")",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh"},
			"consoleMode": "pty",
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
		},
	}}
	applyBusyboxResource(t, envInstance.Dyn.Resource(gameTemplateGVR), tmpl)
}

// applyBusyboxLogTickerTemplate creates a GameTemplate that appends the
// given marker line to /data/game.log every second and declares that
// file as spec.logPath, so the agent sidecar tails it. Used by the WS
// log-tail test — the marker is what the test grep'es for in the
// streamed frames.
func applyBusyboxLogTickerTemplate(t *testing.T, tmplName, marker string) {
	t.Helper()
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": tmplName},
		"spec": map[string]any{
			"displayName": "E2E busybox log-ticker (" + tmplName + ")",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "while true; do echo " + marker + " >> /data/game.log; sleep 1; done"},
			"logPath":     "/data/game.log",
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
		},
	}}
	applyBusyboxResource(t, envInstance.Dyn.Resource(gameTemplateGVR), tmpl)
}

// dialAuthedWS opens a WebSocket against the API client's port-forward,
// reusing its session cookies and CSRF token. Returns the connection
// and a stop func that closes it cleanly.
//
// The chosen path must already be registered on the API router (e.g.
// "/ws/servers/foo/console-pty"). Caller is responsible for the wire
// protocol on top.
func dialAuthedWS(t *testing.T, cli *APIClient, path string) (*websocket.Conn, func()) {
	t.Helper()
	wsURL := strings.Replace(cli.BaseURL, "http://", "ws://", 1) + path

	// websocket.Dial uses the supplied HTTPClient's Jar for cookies, so
	// borrowing the APIClient's jar gives us the gameplane_session cookie
	// without manual scraping.
	dialClient := &http.Client{Jar: cli.HTTP.Jar, Timeout: 0}
	header := http.Header{}
	header.Set("X-Gameplane-CSRF", cli.CSRF)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wsConn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: dialClient,
		HTTPHeader: header,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial ws %s: %v", path, err)
	}
	stop := func() {
		_ = wsConn.Close(websocket.StatusNormalClosure, "test done")
	}
	return wsConn, stop
}

// waitBackupCount polls until exactly want Backups owned by the named
// BackupSchedule are present in the namespace, or fails the test on
// timeout. Used by retention-trim assertions where the count itself is
// the contract under test.
func waitBackupCount(t *testing.T, ns, schedName string, want int, timeout time.Duration) {
	t.Helper()
	ctx := context.Background()
	envInstance.Eventually(t, timeout, func() (bool, string) {
		bks, err := envInstance.Dyn.Resource(backupGVR).Namespace(ns).
			List(ctx, metav1.ListOptions{LabelSelector: "gameplane.local/backup-schedule=" + schedName})
		if err != nil {
			return false, "list backups: " + err.Error()
		}
		// Count only Succeeded backups: retention's contract is about
		// completed snapshots — with a one-minute cron there is almost
		// always an in-flight Backup alongside the kept one, and the
		// trimmer never touches in-flight backups by design.
		got := 0
		for _, item := range bks.Items {
			phase, _, _ := unstructured.NestedString(item.Object, "status", "phase")
			if phase != "Succeeded" {
				continue
			}
			// A Backup retention already deleted lingers Terminating while its
			// snapshot finalizer runs the forget Job; it is no longer kept.
			if item.GetDeletionTimestamp() != nil {
				continue
			}
			got++
		}
		if got == want {
			return true, ""
		}
		return false, "succeeded labelled Backups got=" + itoa(got) + " want=" + itoa(want)
	})
}

func TestGameServer_SharedFixtureKeepsOriginalUID(t *testing.T) {
	t.Parallel()
	const ns = "gameplane-games"
	name := fmt.Sprintf("e2e-shared-fixture-%d", time.Now().UnixNano())
	templates := envInstance.Dyn.Resource(gameTemplateGVR)
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	liveUID := func(resources dynamic.ResourceInterface) types.UID {
		t.Helper()
		obj, err := resources.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("read shared fixture %s: %v", name, err)
		}
		if obj.GetUID() == "" || obj.GetDeletionTimestamp() != nil {
			t.Fatalf("%s %s has no live identity", obj.GetKind(), name)
		}
		return obj.GetUID()
	}
	applyBusyboxTemplate(t, name)
	applyBusyboxGameServer(t, ns, name, name)
	templateUID, serverUID := liveUID(templates), liveUID(servers)

	t.Run("reuse", func(t *testing.T) {
		applyBusyboxTemplate(t, name)
		applyBusyboxGameServer(t, ns, name, name)
	})
	if liveUID(templates) != templateUID || liveUID(servers) != serverUID {
		t.Fatal("reusing the fixtures replaced a resource")
	}
}

// itoa is a tiny strconv.Itoa shim — saves an import in the helper file
// where it's the only usage.
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	n := len(buf)
	for i > 0 {
		n--
		buf[n] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		n--
		buf[n] = '-'
	}
	return string(buf[n:])
}

// ociPushMu serializes the module tests that (delete-and-re)create the
// fixed-name oras-push Job — and, for the signed-bundle test, the cosign
// keypair Secret + sign Job. They run with t.Parallel() so their multi-
// minute registry/module waits overlap the rest of the suite, but they
// must not overlap each other: OCIPush deletes any same-named Job first,
// which would kill a sibling's push mid-flight.
var ociPushMu sync.Mutex

// The credentials-only tests and repository warm-up can start in parallel.
// Two kubectl apply calls could race on the first Secret creation.
func (e *Env) prepareResticCredentials() error {
	e.restic.credentialsOnce.Do(func() {
		e.restic.credentialsErr = e.applyFixture(context.Background(), "backup-restic-secret.yaml")
	})
	return e.restic.credentialsErr
}

func ensureResticCredentials(t *testing.T) {
	t.Helper()
	if err := envInstance.prepareResticCredentials(); err != nil {
		t.Fatalf("restic credentials in %s: %v", envInstance.Context, err)
	}
}

func ensureResticRepo(t *testing.T) {
	t.Helper()
	ensureResticRepoAt(t, envInstance)
}

// Concurrent first backups can race on restic init. Seed the repository once
// for this environment and report the result on each caller's own goroutine.
func ensureResticRepoAt(t *testing.T, e *Env) {
	t.Helper()
	e.restic.repoOnce.Do(func() { e.restic.repoErr = resticWarmup(e) })
	if e.restic.repoErr != nil {
		t.Fatalf("restic warm-up in %s: %v", e.Context, e.restic.repoErr)
	}
}

func resticWarmup(e *Env) error {
	if err := e.prepareResticCredentials(); err != nil {
		return fmt.Errorf("restic credentials: %w", err)
	}
	ctx := context.Background()
	// Check the actual Job inputs here. A missing Secret leaves the pod in
	// CreateContainerConfigError with no logs, even after repository retries.
	secret, err := e.K8s.CoreV1().Secrets("gameplane-games").Get(ctx, "e2e-restic-creds", metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get restic credentials: %w", err)
	}
	if len(secret.Data["repo"]) == 0 || len(secret.Data["password"]) == 0 {
		return fmt.Errorf("e2e-restic-creds requires nonempty repo and password keys")
	}
	if err := e.applyFixture(ctx, "restic-server.yaml"); err != nil {
		return err
	}
	jobAbs, err := filepath.Abs(filepath.Join("fixtures", "restic-warmup-job.yaml"))
	if err != nil {
		return fmt.Errorf("resolve restic-warmup-job.yaml: %w", err)
	}

	// `restic init` writes the repo `config` before the key, so a restic-server
	// eviction (node memory pressure — the usual kind-e2e flake) in that window
	// leaves a config with no key: `restic cat config` can't decrypt and the
	// `|| restic init` fallback 403s forever (rest-server won't overwrite an
	// existing config), so no amount of in-pod retry recovers. Between attempts
	// wipe the server pod's emptyDir (a fresh /data is an empty repo) so the
	// re-init starts clean.
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		if out, err := e.Kubectl(ctx, "rollout", "status", "-n", "gameplane-system",
			"deploy/gameplane-test-restic", "--timeout=90s"); err != nil {
			lastErr = fmt.Errorf("restic server rollout: %w\n%s", err, out)
			continue
		}
		runErr := runResticWarmupJob(e, jobAbs)
		if runErr == nil {
			return nil
		}
		lastErr = runErr
		// Reset the server's repo for the next attempt; the Deployment
		// recreates the pod and the loop's rollout wait blocks on it.
		_, _ = e.Kubectl(ctx, "delete", "pod", "-n", "gameplane-system",
			"-l", "app.kubernetes.io/name=gameplane-test-restic", "--ignore-not-found")
	}
	return fmt.Errorf("restic warm-up failed after 3 attempts: %w", lastErr)
}

// runResticWarmupJob recreates the one-shot init Job and blocks until it
// reaches a terminal state, returning nil once it Completes and an error
// (with the pod log) if it Fails or doesn't finish in time. kubectl delete
// blocks until the old Job's pods clear, so the re-applied Job starts clean.
func runResticWarmupJob(e *Env, jobAbs string) error {
	ctx := context.Background()
	if out, err := e.Kubectl(ctx, "delete", "job", "-n", "gameplane-games",
		"e2e-restic-warmup", "--ignore-not-found"); err != nil {
		return fmt.Errorf("delete old warm-up job: %w\n%s", err, out)
	}
	if out, err := e.Kubectl(ctx, "apply", "-f", jobAbs); err != nil {
		return fmt.Errorf("apply restic-warmup-job.yaml: %w\n%s", err, out)
	}
	deadline := time.Now().Add(120 * time.Second)
	for {
		j, err := e.K8s.BatchV1().Jobs("gameplane-games").Get(ctx, "e2e-restic-warmup", metav1.GetOptions{})
		if err == nil {
			for _, c := range j.Status.Conditions {
				if c.Status != corev1.ConditionTrue {
					continue
				}
				switch c.Type {
				case batchv1.JobComplete:
					return nil
				case batchv1.JobFailed:
					logs, _ := e.Kubectl(ctx, "logs", "-n", "gameplane-games", "job/e2e-restic-warmup", "--tail=50")
					return fmt.Errorf("restic warm-up job failed: %s\nlogs:\n%s", c.Message, logs)
				}
			}
		}
		if time.Now().After(deadline) {
			logs, _ := e.Kubectl(ctx, "logs", "-n", "gameplane-games", "job/e2e-restic-warmup", "--tail=50")
			return fmt.Errorf("restic warm-up job timed out:\nlogs:\n%s", logs)
		}
		time.Sleep(2 * time.Second)
	}
}

// TestE2E_ResticRepoReady warms the shared restic repository and asserts the
// warm-up Job succeeded. It is idempotent with every other ensureResticRepo
// caller and is also run by the e2e-web-live CI job before Playwright
// (backup-restore.spec.ts needs the restic server + initialised repo).
func TestE2E_ResticRepoReady(t *testing.T) {
	t.Parallel()
	ensureResticRepo(t)

	envInstance.Eventually(t, 30*time.Second, func() (bool, string) {
		j, err := envInstance.K8s.BatchV1().Jobs("gameplane-games").
			Get(context.Background(), "e2e-restic-warmup", metav1.GetOptions{})
		if err != nil {
			return false, "get warm-up job: " + err.Error()
		}
		if j.Status.Succeeded < 1 {
			return false, fmt.Sprintf("job e2e-restic-warmup succeeded=%d, want >= 1", j.Status.Succeeded)
		}
		return true, ""
	})
}
