package access

import (
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestScheduleCombinedChangesAndJobEffects(t *testing.T) {
	before := map[string]any{"strategy": "volume-snapshot", "serverRef": map[string]any{"name": "one"}, "schedule": "0 1 * * *", "suspend": true}
	after := map[string]any{"strategy": "volume-snapshot", "serverRef": map[string]any{"name": "two"}, "schedule": "0 2 * * *", "suspend": false, "retention": map[string]any{"keepLast": int64(3)}}
	changes, ok := ScheduleChanges(before, after)
	if !ok || !slices.Equal(changes, []string{"schedules.retarget", "schedules.edit", "schedules.resume", "schedules.retention"}) {
		t.Fatal(changes, ok)
	}
	s := Snapshot{enabled: true, Target: target("one"), UserID: 3, PrimaryAdmin: true}
	b := Binding{Snapshot: s, Server: Server{Target: s.Target}}
	job := &unstructured.Unstructured{Object: map[string]any{"spec": after}}
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 3})
	op := sa.Operation{Transport: "HTTP", Name: "PUT /schedules/{name}"}
	if d := RecoveryDecision(ctx, b, "schedules.resume", op, job, true); d.Status != Permitted {
		t.Fatal(d)
	}
	b.Snapshot.blocks = []block{{action: "backups.delete"}}
	if d := RecoveryDecision(ctx, b, "schedules.resume", op, job, true); d.Status != Denied {
		t.Fatalf("pruning bypassed Block: %+v", d)
	}
	if d := RecoveryDecision(ctx, b, "schedules.pause", op, job, true); d.Status != Permitted {
		t.Fatal(d)
	}
	after["powerPolicy"] = "stop-copy-restart"
	delete(after, "retention")
	b.Snapshot.blocks = []block{{action: "power.start"}}
	if d := RecoveryDecision(ctx, b, "schedules.resume", op, job, true); d.Status != Denied {
		t.Fatal(d)
	}
}

func TestChildAdmissionEvidenceMustAgree(t *testing.T) {
	o := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"origin": map[string]any{"serverUID": "old"}}}}
	if ChildServerUID("backups", o) != "old" {
		t.Fatal("missing scheduled origin")
	}
	o.SetAnnotations(map[string]string{RecoveryServerUID: "replacement"})
	if ChildServerUID("backups", o) != "" {
		t.Fatal("conflicting UIDs accepted")
	}
}

func runtimeObject(kind, name, uid string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"kind": kind, "apiVersion": "gameplane.local/v1alpha1",
		"metadata": map[string]any{"namespace": scope.DefaultNamespace, "name": name, "uid": uid},
	}}
}

func (f fixture) runtime(objects ...runtime.Object) Runtime {
	client := &kube.Client{
		Dynamic: dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
			map[schema.GroupVersionResource]string{kube.GVRs["servers"]: "GameServerList"}, objects...),
		Typed: kubefake.NewClientset(
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "registration-a"}},
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "namespace-a"}},
		),
	}
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, client)
	return Runtime{Registry: reg, Store: f.replica}
}

func TestFailedRestoreSnapshotRequiresFleetReaderAndMissingDestination(t *testing.T) {
	f := newPolicy(t)
	a := target("gone")
	a.Namespace = scope.DefaultNamespace
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	restore := runtimeObject("Restore", "restore", "restore-uid")
	restore.SetAnnotations(map[string]string{RecoveryServerUID: a.UID})
	restore.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": a.Name}}
	restore.Object["status"] = map[string]any{"phase": "Failed"}
	rt := f.runtime()
	assert := func(want bool) Snapshot {
		t.Helper()
		snap, ok := rt.FailedRestoreSnapshot(ctx, alex, a.Cluster, a.Namespace, restore)
		if ok != want || !ok && snap.UserID != 0 {
			t.Fatalf("failed restore snapshot: got %+v, ok=%v, want %v", snap, ok, want)
		}
		if ok {
			current, err := Load(ctx, f.replica, alex, a)
			if err != nil || snap.Target.UID != a.UID || !snap.SameAuthority(current) {
				t.Fatalf("snapshot disagrees with current authority: %+v, %v", snap, err)
			}
		}
		return snap
	}
	f.direct(a, "administrator")
	assert(false)
	f.binding(a, "archive-reader", a.Namespace, a.NamespaceUID)
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES('archive-reader','backups:read')")
	assert(false)
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES('archive-reader','servers:read')")
	before := assert(true)
	if _, ok := rt.FailedRestoreSnapshot(auth.WithUser(ctx, &auth.User{ID: alex + 1}), alex, a.Cluster, a.Namespace, restore); ok {
		t.Fatal("mismatched actor saw a deleted server")
	}
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('revoke',?,'local','registration-a',?,'namespace-a',?,?,'restores.view','[]')`, alex, a.Namespace, a.Name, a.UID)
	assert(false)
	after, err := Load(ctx, f.replica, alex, a)
	if err != nil || before.SameAuthority(after) {
		t.Fatalf("new Block did not invalidate the fleet review: %v", err)
	}
	f.exec("DELETE FROM access_blocks")
	restore.Object["status"] = map[string]any{"phase": "Running"}
	assert(false)
	restore.Object["status"] = map[string]any{"phase": "Failed"}
	restore.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "invalid/name"}}
	assert(false)
	restore.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": a.Name}}
	rt.Registry.Default().Dynamic = nil
	assert(false)
	rt = f.runtime(runtimeObject("GameServer", a.Name, "replacement"))
	assert(false)
	rt = f.runtime()
	assert(true)
}

func TestProvisionBindingOnlyUsesFuturePlacement(t *testing.T) {
	const ns = scope.DefaultNamespace
	f := newPolicy(t)
	old := target("survival")
	old.Namespace = ns
	prior := runtimeObject("GameServer", old.Name, old.UID)
	prior.SetAnnotations(map[string]string{"gameplane.local/owner-id": "39"})
	rt := f.runtime(prior)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	f.direct(old, "power-user")
	job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{}}}
	check := func(name, want string) {
		t.Helper()
		b, err := rt.ProvisionBinding(ctx, alex, old.Cluster, ns, name)
		if err != nil {
			t.Fatal(err)
		}
		target := b.Server.Target
		if target.UID != "" || target.OwnerID != 0 || target.RegistrationUID != old.RegistrationUID ||
			target.NamespaceUID != old.NamespaceUID || target.Name != name || b.Snapshot.HasServerRole("power-user") {
			t.Fatalf("wrong future identity or existing assignment: %+v", b)
		}
		d := RecoveryDecision(ctx, b, "schedules.create", Projection("schedules.create"), job, true)
		if d.Status != want {
			t.Fatalf("create schedule on %q: got %+v, want %s", name, d, want)
		}
	}
	check(old.Name, Denied)
	f.exec("INSERT INTO server_access_roles(id,name,grants) VALUES('backup-jobs','Backup jobs',?)", grantsJSON(t, []sa.Grant{
		{Action: "server.view"}, {Action: "backups.view"}, {Action: "backups.create"}, {Action: "schedules.view"},
	}))
	f.binding(old, "backups", ns, old.NamespaceUID, "backup-jobs")
	check(old.Name, Denied)
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES('backups','schedules:write')")
	check(old.Name, Permitted)
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('old',?,'local','registration-a',?,'namespace-a',?,?,'backups.create','[]')`, alex, ns, old.Name, old.UID)
	check(old.Name, Denied)
	check("other", Permitted)
	f.exec(`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,action,selectors)
		VALUES('all','backup-jobs','local','registration-a',?,'namespace-a','schedules.view','[]')`, ns)
	check("other", Denied)
	f.exec("DELETE FROM access_blocks")
	f.exec("UPDATE user_role_bindings SET namespace_uid='replaced' WHERE binding_kind='workload'")
	check("other", Denied)
	for _, bad := range []struct {
		user         int64
		cl, ns, name string
	}{{alex + 1, old.Cluster, ns, "other"}, {alex, "unknown", ns, "other"}, {alex, old.Cluster, "*", "other"},
		{alex, old.Cluster, "other", "other"}, {alex, old.Cluster, ns, ""}, {alex, old.Cluster, ns, "other/invalid"}} {
		if _, err := rt.ProvisionBinding(ctx, bad.user, bad.cl, bad.ns, bad.name); err == nil {
			t.Fatalf("invalid placement accepted: %+v", bad)
		}
	}
}

func TestProvisionContentBindingUsesLiveDestinationPolicy(t *testing.T) {
	const ns = scope.DefaultNamespace
	f := newPolicy(t)
	old := target("survival")
	old.Namespace = ns
	f.direct(old, "administrator")
	desired := runtimeObject("GameServer", old.Name, old.UID)
	desired.SetAnnotations(map[string]string{"gameplane.local/owner-id": "39", kube.EffectiveTemplateRevisionAnnotation: "copied-revision"})
	desired.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "game"}}
	template := runtimeObject("GameTemplate", "game", "fresh")
	template.SetNamespace("")
	template.Object["spec"] = map[string]any{
		"image": "default", "versions": []any{
			map[string]any{"id": "plain", "loader": "plain", "image": "plain-image"},
			map[string]any{"id": "modded", "loader": "fabric", "image": "fresh-image", "default": true},
		},
		"customVersion": map[string]any{
			"pattern": "^1[.][0-9]+$", "versionEnv": "VERSION",
			"loaders": []any{map[string]any{"loader": "fabric"}, map[string]any{"loader": "forge"}},
			"images":  []any{map[string]any{"image": "custom-image"}},
		},
		"capabilities": map[string]any{"mods": map[string]any{
			"loaders":  map[string]any{"fabric": map[string]any{"path": "mods"}},
			"registry": map[string]any{"providers": []any{map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": "PACK"}}}},
		}},
	}
	rt := f.runtime(template)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	load := func() Binding {
		t.Helper()
		b, err := rt.ProvisionContentBinding(ctx, alex, old.Cluster, ns, desired)
		if err != nil {
			t.Fatal(err)
		}
		if b.Server.Target.UID != "" || b.Server.Target.OwnerID != 0 || b.Server.Object.GetUID() != "" || len(b.Server.Object.GetAnnotations()) != 0 || b.Snapshot.HasServerRole("administrator") {
			t.Fatalf("copied source authority: %+v", b.Server.Target)
		}
		return b
	}
	check := func(want string) {
		t.Helper()
		b := load()
		for _, action := range []string{"content.install", "content.packInstall"} {
			if result := ContentDecision(ctx, b, action, Projection(action), true, []Request{req("power.restart")}); result.Status != want {
				t.Fatalf("%s got %+v, want %s", action, result, want)
			}
			if result := ContentDecision(ctx, b, action, Projection(action), false, nil); result.Status == Permitted {
				t.Fatalf("unverified content permitted on new server: %+v", result)
			}
		}
	}
	check(Denied)
	f.exec("INSERT INTO server_access_roles(id,name,grants) VALUES('install','Content installer',?)", grantsJSON(t, []sa.Grant{
		{Action: "server.view"}, {Action: "content.view"}, {Action: "content.browse"}, {Action: "content.install"}, {Action: "content.packInstall"},
	}))
	f.binding(old, "installers", ns, old.NamespaceUID, "install")
	check(Denied)
	f.exec("INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES('installers','power-user')")
	check(Permitted)
	b := load()
	if b.Server.image != "fresh-image" || b.Server.dataRoot != "/data" || b.Server.templateUID != "fresh" {
		t.Fatal("missing destination template, image or path")
	}
	source := b.Server
	source.Target.Template = "verified/source"
	if !source.SameContentRuntime(b.Server) || source.SameContentPolicy(b.Server) {
		t.Fatal("runtime comparison transferred source authority")
	}
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
		VALUES('install-block',?,'local','registration-a',?,'namespace-a','content.browse','[]')`, alex, ns)
	check(Denied)
	f.exec("DELETE FROM access_blocks")
	spec := desired.Object["spec"].(map[string]any)
	choice := map[string]any{"version": "1.7", "loader": "fabric"}
	spec["customVersion"] = choice
	custom := load()
	if custom.Server.image != "custom-image" || custom.Server.SameContentRuntime(b.Server) {
		t.Fatal("custom version used the catalog default")
	}
	check(Permitted)
	choice["version"] = "1.8"
	if custom.Server.SameContentRuntime(load().Server) {
		t.Fatal("different custom selections matched on the same image")
	}
	choice["loader"] = "forge"
	check(Unavailable) // No forge mod path on this template.
	for _, invalid := range []map[string]any{
		{"version": "1.8", "loader": "unknown"},
		{"version": "1.7", "loader": "fabric", "image": "shadow"},
		{"version": "1.7+fabric", "loader": "fabric"},
	} {
		spec["customVersion"] = invalid
		if _, err := rt.ProvisionContentBinding(ctx, alex, old.Cluster, ns, desired); err == nil {
			t.Fatalf("invalid custom selection accepted: %v", invalid)
		}
	}
	spec["version"], spec["customVersion"] = "plain", choice
	if _, err := rt.ProvisionContentBinding(ctx, alex, old.Cluster, ns, desired); err == nil {
		t.Fatal("accepted both version fields")
	}
	delete(spec, "customVersion")
	spec["image"] = "override"
	spec["version"] = "plain"
	check(Unavailable)
	if live := load(); live.Server.image != "override" || b.Server.SameContentPolicy(live.Server) {
		t.Fatal("selected version or image did not affect provisioning")
	}
	spec["version"] = "unknown"
	if _, err := rt.ProvisionContentBinding(ctx, alex, old.Cluster, ns, desired); err == nil {
		t.Fatal("unknown version accepted")
	}
	delete(spec, "version")
	desired.SetNamespace("other")
	if _, err := rt.ProvisionContentBinding(ctx, alex, old.Cluster, ns, desired); err == nil {
		t.Fatal("wrong namespace accepted")
	}
	desired.SetNamespace("")
	if _, err := rt.ProvisionContentBinding(auth.WithMCPToken(ctx, 7), alex, old.Cluster, ns, desired); err == nil {
		t.Fatal("MCP could provision content")
	}
	if _, err := rt.ProvisionContentBinding(auth.WithSFTPCaller(ctx, auth.SFTPCaller{SessionID: 1, Cluster: old.Cluster}), alex, old.Cluster, ns, desired); err == nil {
		t.Fatal("SFTP could provision content")
	}
	k, _ := rt.Registry.Get(old.Cluster)
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	if err := templates.Delete(ctx, "game", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.ProvisionContentBinding(ctx, alex, old.Cluster, ns, desired); err == nil {
		t.Fatal("removed template accepted")
	}
	template.SetUID("replacement")
	if _, err := templates.Create(ctx, template, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	delete(spec, "image")
	if b.Server.SameContentRuntime(load().Server) {
		t.Fatal("replacement template matched prior placement")
	}
	f.exec("UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", alex)
	if _, err := rt.ProvisionContentBinding(ctx, alex, old.Cluster, ns, desired); err == nil {
		t.Fatal("stale credential could provision content")
	}
}

func TestRestoreChildUsesVerifiedCSISourceOnlyBeforeDestinationEstablished(t *testing.T) {
	const ns = scope.DefaultNamespace
	ctx := t.Context()
	f := newPolicy(t)
	source := runtimeObject("GameServer", "source", "source-uid")
	backup := runtimeObject("Backup", "backup", "backup-uid")
	backup.SetAnnotations(map[string]string{RecoveryServerUID: "source-uid"})
	backup.Object["spec"] = map[string]any{"strategy": "volume-snapshot", "serverRef": map[string]any{"name": "source"}}
	restore := runtimeObject("Restore", "restore", "restore-uid")
	restore.SetAnnotations(map[string]string{RecoverySourceUID: "source-uid", RecoveryBackupUID: "backup-uid"})
	restore.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "target"}, "backupRef": map[string]any{"name": "backup"}}
	rt := f.runtime(source, backup)
	if b, err := rt.ChildBinding(ctx, alex, "local", ns, "restores", restore); err != nil || b.Server.Target.UID != "source-uid" {
		t.Fatalf("verified CSI source: %v, %v", b.Server.Target, err)
	}
	denied := func(obj *unstructured.Unstructured) {
		t.Helper()
		if b, err := rt.ChildBinding(ctx, alex, "local", ns, "restores", obj); err == nil {
			t.Fatalf("unverified child bound to %v for %v", b.Server.Target, obj)
		}
	}
	for _, plan := range []any{"target-uid", int64(123)} {
		conflict := restore.DeepCopy()
		conflict.SetAnnotations(map[string]string{RecoverySourceUID: "source-uid", RecoveryBackupUID: "backup-uid", RecoveryServerUID: "other-server"})
		conflict.Object["status"] = map[string]any{"recoveryPlan": map[string]any{"targetUID": plan}}
		denied(conflict)
	}
	wrong := restore.DeepCopy()
	wrong.SetAnnotations(map[string]string{RecoverySourceUID: "source-uid", RecoveryBackupUID: "replaced-uid"})
	denied(wrong)
	wrong.SetAnnotations(map[string]string{RecoverySourceUID: "another-source", RecoveryBackupUID: "backup-uid"})
	denied(wrong)
	// Only volume snapshots restore to a new target. A missing destination
	// pin on an in-place restore cannot silently transfer its visibility.
	if err := unstructured.SetNestedField(backup.Object, "restic-snapshot", "spec", "strategy"); err != nil {
		t.Fatal(err)
	}
	rt = f.runtime(source, backup)
	denied(restore)
}
