package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestSchedulePreviewAndWriteUseLiveInputs(t *testing.T) {
	const ns = scope.DefaultNamespace
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	user := seedUser(t, store, "scheduler", assignedServersOnly, "")
	gs := fleetObject("GameServer", ns, "arena", "server-uid")
	gs.Object["spec"] = map[string]any{"backupPolicy": map[string]any{"repoRef": map[string]any{"name": "gitops"}}}
	other := gs.DeepCopy()
	other.SetName("other")
	other.SetUID("other-uid")
	for _, server := range []*unstructured.Unstructured{gs, other} {
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
			VALUES(?,'local',?,?,'local-generation',?,?,
			'[{"action":"server.view"},{"action":"schedules.view"},{"action":"schedules.edit"},{"action":"schedules.pause"},{"action":"schedules.resume"},{"action":"schedules.retarget"},{"action":"schedules.delete"},{"action":"backups.view"},{"action":"backups.create"}]')`,
			user, ns, server.GetName(), "uid-"+ns, string(server.GetUID())); err != nil {
			t.Fatal(err)
		}
	}
	schedule := fleetObject("BackupSchedule", ns, "midnight", "schedule-uid")
	schedule.SetAnnotations(map[string]string{access.RecoveryServerUID: "server-uid", access.RecoveryDestinationUID: "repo-uid"})
	schedule.SetResourceVersion("23")
	schedule.SetGeneration(4)
	schedule.Object["spec"] = map[string]any{
		"serverRef": map[string]any{"name": "arena"}, "schedule": "0 0 * * *", "strategy": "restic-snapshot",
		"repoRef": map[string]any{"name": "gitops", "key": "repo"},
	}
	managed := schedule.DeepCopy()
	managed.SetName("arena-auto")
	managed.SetUID("managed-uid")
	managed.SetAnnotations(nil) // older schedules have only controller evidence
	managed.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(gs, gs.GroupVersionKind())})
	managed.Object["status"] = map[string]any{"nextScheduleTime": "2026-12-12T00:00:00Z", "lastSuccessfulTime": "2026-12-11T00:00:00Z"}
	local, _ := reg.Get("local")
	k := fleetTestClient(gs, other, schedule, managed)
	k.Typed = local.Typed
	reg.Set("local", k)
	secrets := k.Typed.CoreV1().Secrets(ns)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name: "gitops", Namespace: ns, UID: "repo-uid", Labels: map[string]string{destinationLabel: "true"},
	}, Data: map[string][]byte{"repo": []byte("s3:bucket/gitops"), "password": []byte("secret")}}
	if _, err := secrets.Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	k.Typed.(*kubefake.Clientset).PrependReactor("list", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", errors.New("named get only"))
	})
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: user})))
		})
	})
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
	MountResources(r, reg, store)
	MountServerSettings(r, reg, nil)
	call := func(method, path string, payload any, want int) string {
		t.Helper()
		rr := do(t, r, method, path, payload)
		if rr.Code != want {
			t.Fatalf("%s %s got %d %s, want %d", method, path, rr.Code, rr.Body, want)
		}
		return rr.Body.String()
	}

	var listed unstructured.UnstructuredList
	data := call("GET", "/schedules", nil, 200)
	if err := json.Unmarshal([]byte(data), &listed); err != nil || len(listed.Items) != 2 || strings.Contains(data, "gitops") {
		t.Fatalf("schedule projection: %v, %s", err, data)
	}
	for i := range listed.Items {
		item := &listed.Items[i]
		if item.GetName() == "arena-auto" {
			owner := metav1.GetControllerOf(item)
			if owner == nil || owner.UID != gs.GetUID() || strAt(item, "status", "nextScheduleTime") != "2026-12-12T00:00:00Z" ||
				strAt(item, "status", "lastSuccessfulTime") != "2026-12-11T00:00:00Z" {
				t.Fatalf("missing controller identity or scheduled times: %s", data)
			}
		}
	}
	conflict := managed.DeepCopy()
	conflict.SetAnnotations(map[string]string{access.RecoveryServerUID: "other-server"})
	if access.ChildServerUID("schedules", conflict) != "" {
		t.Fatal("conflicting controller UID and admission pin accepted")
	}
	if got := call("GET", "/servers/arena/access/recovery-options?expectedUid=server-uid", nil, 200); strings.TrimSpace(got) != `["gitops"]` {
		t.Fatalf("named destination: %s", got)
	}
	const path = "/schedules/midnight"
	read := func(url string) *unstructured.Unstructured {
		t.Helper()
		var obj unstructured.Unstructured
		if err := json.Unmarshal([]byte(call("GET", url, nil, 200)), &obj); err != nil {
			t.Fatal(err)
		}
		return &obj
	}
	preview := func(action string, job *unstructured.Unstructured, generation int64, want string) {
		t.Helper()
		item := previewRequest{Action: action, Operation: recoveryOp("PUT", "/schedules/{name}"), Value: job.Object,
			Resource: &previewResource{UID: string(job.GetUID()), Name: job.GetName(), Generation: generation}}
		body := call("POST", "/servers/arena/access/preview", map[string]any{"requests": []previewRequest{item}}, 200)
		var decisions []access.Decision
		if err := json.Unmarshal([]byte(body), &decisions); err != nil || len(decisions) != 1 || decisions[0].Status != want {
			t.Fatalf("%s preview: %s, want %s", action, body, want)
		}
	}
	// Both servers permit retargeting. Only the live controller prevents a
	// move, even if the caller omits the owner from the proposal.
	const managedPath = "/schedules/arena-auto"
	move := read(managedPath)
	move.SetOwnerReferences(nil)
	_ = unstructured.SetNestedField(move.Object, "other", "spec", "serverRef", "name")
	preview("schedules.retarget", move, 4, access.Unavailable)
	call("PUT", managedPath, move.Object, 403)
	sameServer := read(managedPath)
	if strAt(sameServer, "spec", "serverRef", "name") != gs.GetName() || access.ChildServerUID("schedules", sameServer) != string(gs.GetUID()) {
		t.Fatal("rejected retarget changed the managed schedule")
	}
	_ = unstructured.SetNestedField(sameServer.Object, "volume-snapshot", "spec", "strategy")
	preview("schedules.retarget", sameServer, 4, access.Unavailable)
	call("PUT", managedPath, sameServer.Object, 403)
	managedEdit := read(managedPath)
	_ = unstructured.SetNestedField(managedEdit.Object, "0 2 * * *", "spec", "schedule")
	preview("schedules.edit", managedEdit, managedEdit.GetGeneration(), access.Unavailable)
	call("PUT", managedPath, managedEdit.Object, 403)
	previewDelete := func(job *unstructured.Unstructured, want string) {
		t.Helper()
		item := previewRequest{Action: "schedules.delete", Operation: access.Projection("schedules.delete"), Resource: &previewResource{UID: string(job.GetUID()), Name: job.GetName(), Generation: job.GetGeneration()}}
		data := call("POST", "/servers/"+strAt(job, "spec", "serverRef", "name")+"/access/preview", map[string]any{"requests": []previewRequest{item}}, 200)
		var result []access.Decision
		if json.Unmarshal([]byte(data), &result) != nil || len(result) != 1 || result[0].Status != want {
			t.Fatalf("schedule delete preview = %s want %s", data, want)
		}
	}
	previewDelete(managedEdit, access.Unavailable)
	call("DELETE", managedPath, nil, 404)
	if strAt(read(managedPath), "spec", "schedule") != "0 0 * * *" {
		t.Fatal("generic schedule operation changed the managed schedule")
	}

	badTime := read(path)
	for _, value := range []string{"99 2 * * *", "0 2 1 13 *", "60 0 * * * *", "TZ=UTC\t0\t0\t*\t*\t*"} {
		_ = unstructured.SetNestedField(badTime.Object, value, "spec", "schedule")
		preview("schedules.edit", badTime, 4, access.Unavailable)
		call("PUT", path, badTime.Object, 403)
	}
	if strAt(read(path), "spec", "schedule") != "0 0 * * *" {
		t.Fatal("invalid cron changed the schedule")
	}
	edit := read(path)
	edit.SetResourceVersion("22")
	_ = unstructured.SetNestedField(edit.Object, "0 1 * * *", "spec", "schedule")
	preview("schedules.edit", edit, 4, access.Permitted)
	preview("schedules.edit", edit, 3, access.Unavailable)
	preview("schedules.edit", edit, 0, access.Unavailable)
	call("PUT", path, edit.Object, 403)

	var full string
	if err := store.DB.QueryRowContext(ctx, "SELECT grants FROM server_access_memberships WHERE user_id=? AND server_uid=?", user, string(gs.GetUID())).Scan(&full); err != nil {
		t.Fatal(err)
	}
	setGrants := func(grants string) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, "UPDATE server_access_memberships SET grants=? WHERE user_id=? AND server_uid=?", grants, user, string(gs.GetUID())); err != nil {
			t.Fatal(err)
		}
	}
	for _, paused := range []bool{true, false} {
		job := read(path)
		_ = unstructured.SetNestedField(job.Object, paused, "spec", "suspend")
		if !paused {
			// Preserve the independent assignment on the other server. It must
			// not supply any missing duty on the original schedule.
			const base = `[{"action":"server.view"},{"action":"schedules.view"},{"action":"backups.view"},{"action":"backups.create"}`
			setGrants(base + "]")
			reject := func(proposal *unstructured.Unstructured) {
				t.Helper()
				preview("schedules.resume", proposal, job.GetGeneration(), access.Denied)
				call("PUT", path, proposal.Object, 403)
				live := read(path)
				suspended, _, _ := unstructured.NestedBool(live.Object, "spec", "suspend")
				_, retained, _ := unstructured.NestedMap(live.Object, "spec", "retention")
				if !suspended || retained || strAt(live, "spec", "serverRef", "name") != gs.GetName() {
					t.Fatal("failed resume changed the live schedule")
				}
			}
			reject(job)
			setGrants(base + `,{"action":"schedules.resume"}]`)
			prune := job.DeepCopy()
			_ = unstructured.SetNestedMap(prune.Object, map[string]any{"keepLast": int64(2)}, "spec", "retention")
			reject(prune)
			move := job.DeepCopy()
			_ = unstructured.SetNestedField(move.Object, "other", "spec", "serverRef", "name")
			reject(move)
			preview("schedules.resume", job, job.GetGeneration(), access.Permitted)
		}
		call("PUT", path, job.Object, 200)
	}
	setGrants(full)
	schedules := k.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(ns)
	saved, err := schedules.Get(ctx, "midnight", metav1.GetOptions{})
	if err != nil || saved.GetAnnotations()[access.RecoveryDestinationUID] != "repo-uid" || strAt(saved, "spec", "repoRef", "name") != "gitops" {
		t.Fatalf("named destination lost on resume: %v, %v", saved, err)
	}
	// An explicitly empty admission pin cannot become an unpinned legacy
	// record through an edit, even when the target policy names this Secret.
	missing := saved.DeepCopy()
	pins := missing.GetAnnotations()
	pins[access.RecoveryDestinationUID] = ""
	missing.SetAnnotations(pins)
	if _, err := schedules.Update(ctx, missing, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	change := read(path)
	_ = unstructured.SetNestedField(change.Object, "0 2 * * *", "spec", "schedule")
	preview("schedules.edit", change, change.GetGeneration(), access.Unavailable)
	call("PUT", path, change.Object, 403)
	if _, err := schedules.Update(ctx, saved, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}

	// A re-created repository must never take over a long-lived schedule via
	// an unrelated edit or resume, even when the server policy names it.
	if err := secrets.Delete(ctx, "gitops", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	replacement := secret.DeepCopy()
	replacement.UID = "replacement"
	if _, err := secrets.Create(ctx, replacement, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pause := read(path)
	_ = unstructured.SetNestedField(pause.Object, true, "spec", "suspend")
	call("PUT", path, pause.Object, 200)
	resume := read(path)
	_ = unstructured.SetNestedField(resume.Object, false, "spec", "suspend")
	preview("schedules.resume", resume, resume.GetGeneration(), access.Unavailable)
	call("PUT", path, resume.Object, 403)
	saved, err = schedules.Get(ctx, "midnight", metav1.GetOptions{})
	if err != nil || saved.GetAnnotations()[access.RecoveryDestinationUID] != "repo-uid" {
		t.Fatalf("pause replaced the destination pin: %v %v", saved, err)
	}

	next := read(path)
	_ = unstructured.SetNestedField(next.Object, "volume-snapshot", "spec", "strategy")
	preview("schedules.retarget", next, next.GetGeneration(), access.Permitted)
	call("PUT", path, next.Object, 200)
	saved, err = schedules.Get(ctx, "midnight", metav1.GetOptions{})
	if err != nil || saved.GetAnnotations()[access.RecoveryDestinationUID] != "" || strAt(saved, "spec", "repoRef", "name") != "" || strAt(saved, "spec", "strategy") != "volume-snapshot" {
		t.Fatalf("snapshot transition retained the former repository: %v, %v", saved, err)
	}
	independent := read(path)
	_ = unstructured.SetNestedField(independent.Object, "other", "spec", "serverRef", "name")
	preview("schedules.retarget", independent, independent.GetGeneration(), access.Permitted)
	call("PUT", path, independent.Object, 200)
	saved, err = schedules.Get(ctx, "midnight", metav1.GetOptions{})
	if err != nil || access.ChildServerUID("schedules", saved) != string(other.GetUID()) || strAt(saved, "spec", "serverRef", "name") != other.GetName() {
		t.Fatalf("independent schedule did not move: %v, %v", saved, err)
	}
	previewDelete(saved, access.Permitted)
	call("DELETE", path, nil, http.StatusNoContent)
}

func TestSnapshotSourceAndFailedHistoryRespectBlocks(t *testing.T) {
	const ns = scope.DefaultNamespace
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "recovery-fleet", "servers:read", "servers:write", "backups:read", "backups:restore")
	id := seedUser(t, store, "recovery-reader", "recovery-fleet", "")
	if err := store.SetClusterRoleBinding(ctx, nil, id, "local", "recovery-fleet"); err != nil {
		t.Fatal(err)
	}
	perms, err := auth.LoadPrimaryPerms(ctx, store.DB, id)
	if err != nil {
		t.Fatal(err)
	}
	ctx = auth.WithUser(ctx, &auth.User{ID: id, Perms: perms})
	gs := fleetObject("GameServer", ns, "source", "source-uid")
	snapshot, backup := snapshotSourceObjects()
	backup.SetAnnotations(map[string]string{access.RecoveryServerUID: "source-uid"})
	backup.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "source"}, "strategy": "volume-snapshot"}
	k := fleetTestClient(gs, backup, snapshot)
	local, _ := reg.Get("local")
	k.Typed = local.Typed
	reg.Set("local", k)
	rt := &access.Runtime{Registry: reg, Store: store}
	ctx = access.WithRuntime(ctx, rt)
	desired := snapshotSourceServer("copy")
	validate := func() error { return validateSnapshotDataSource(ctx, k, "local", ns, desired, nil) }
	if err := validate(); err != nil {
		t.Fatalf("eligible snapshot refused: %v", err)
	}
	existing := snapshotSourceServer(gs.GetName())
	validateExisting := func() error { return validateSnapshotDataSource(ctx, k, "local", ns, existing, gs) }
	if err := validateExisting(); err != nil {
		t.Fatalf("eligible snapshot on current server refused: %v", err)
	}
	block := func(action string) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
			VALUES('source-block',?,'local','local-generation',?,?,'source','source-uid',?,'[]')`, id, ns, "uid-"+ns, action); err != nil {
			t.Fatal(err)
		}
	}
	unblock := func() {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, "DELETE FROM access_blocks WHERE id='source-block'"); err != nil {
			t.Fatal(err)
		}
	}
	for _, action := range []string{"server.view", "backups.view", "backups.download", "restores.view", "restores.createNew"} {
		block(action)
		if err := validate(); err == nil {
			t.Fatalf("snapshot creation bypassed %s Block", action)
		}
		unblock()
	}
	for _, action := range []string{"restores.view", "restores.applyExisting"} {
		block(action)
		if err := validateExisting(); err == nil {
			t.Fatalf("snapshot selection bypassed target %s Block", action)
		}
		if err := validateSnapshotDataSource(ctx, k, "local", ns, existing.DeepCopy(), existing); err != nil {
			t.Fatalf("unchanged snapshot rechecked: %v", err)
		}
		unblock()
	}
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	if err := servers.Delete(ctx, gs.GetName(), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err == nil {
		t.Fatal("snapshot creation succeeded without a live source")
	}
	failed := fleetObject("Restore", ns, "failed-restore", "restore-uid")
	failed.SetAnnotations(map[string]string{access.RecoveryServerUID: "source-uid"})
	failed.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "source"}}
	failed.Object["status"] = map[string]any{"phase": "Failed", "message": "private diagnostic"}
	history := func(want bool) {
		t.Helper()
		projection, ok := projectRecoveryRow(ctx, rt, id, "local", ns, "restores", failed, recoveryOp("GET", "/fleet/restores"), nil)
		if ok != want || ok && (strAt(projection, "status", "phase") != "Failed" || projection.Object["spec"] != nil || strAt(projection, "status", "message") != "") {
			t.Fatalf("history projection = %v, want visible=%v", projection, want)
		}
	}
	history(true)
	block("server.view")
	history(false)
	unblock()
	gs.SetUID("different-server")
	if _, err := servers.Create(ctx, gs, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	history(false)
	if err := validate(); err == nil {
		t.Fatal("replacement server inherited a snapshot")
	}
}
