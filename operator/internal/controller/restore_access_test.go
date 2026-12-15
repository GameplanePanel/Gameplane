package controller

import (
	"context"
	"errors"
	"testing"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestSnapshotRestoreUsesNewAdmissionAndStartsWithCaptureOff(t *testing.T) {
	for _, state := range []string{
		"valid", "no policy", "missing approval", "changed destination", "repository as environment", "extra approval",
		"invalid source", "missing snapshot UID", "replaced snapshot", "changed backup", "missing creator", "invalid creator",
		"copied content", "unapproved mods", "unapproved pack", "source pack request", "blank source revision",
		"raw override only", "legacy configuration", "append override", "raw rcon", "raw password",
		"portal alias", "rcon alias", "shared tunnel", "reserved tunnel",
	} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			scheme := scrapeScheme(t)
			if err := snapshotv1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			gs := inlineServer()
			gs.Annotations[accessDestinationUID] = "old-source-pin"
			gs.Annotations["gameplane.local/owner-id"] = "889"
			gs.Annotations["gameplane.local/owner"] = "source-owner"
			gs.Annotations["gameplane.local/collaborators"] = "[123]"
			gs.Generation = 3
			gs.Spec.TemplateRef.Name = "game"
			ttl := int32(480)
			gs.Spec.Capture = &gp.CaptureConfiguration{Enabled: true, NodeDiagnostic: true, RetentionSeconds: &ttl}
			tmpl := &gp.GameTemplate{ObjectMeta: metav1.ObjectMeta{Name: "game", UID: "tmpl-uid", Generation: 2}}
			secret := scheduledDestination()
			backup := &gp.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "source", Namespace: provNS, UID: "backup-uid"},
				Spec:       gp.BackupSpec{ServerRef: gp.LocalObjectRef{Name: gs.Name}, Strategy: "volume-snapshot"},
				Status:     gp.BackupStatus{Phase: gp.BackupPhaseSucceeded, SnapshotID: "snapshot", VolumeSnapshotContentName: "content"},
			}
			snapshot := &snapshotv1.VolumeSnapshot{
				ObjectMeta: metav1.ObjectMeta{Name: "snapshot", Namespace: provNS, UID: "snapshot-uid",
					OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(backup, gp.GroupVersion.WithKind("Backup"))}},
				Status: &snapshotv1.VolumeSnapshotStatus{ReadyToUse: ptrTo(true), BoundVolumeSnapshotContentName: ptrTo("content")},
			}
			rs := &gp.Restore{
				ObjectMeta: metav1.ObjectMeta{Name: "new-restore", Namespace: provNS, UID: "restore-id", Annotations: map[string]string{
					accessSnapshotUID: "snapshot-uid", accessBackupUID: "backup-uid", accessSourceServerUID: string(gs.UID), accessSourceGeneration: "3", accessTemplateRevision: "",
					accessTemplateUID: "tmpl-uid", accessTemplateGeneration: "2", accessDestinationUID: "dest-uid",
					accessCreatorID: "145", accessCreatorName: "restorer",
				}},
				Spec:   gp.RestoreSpec{ServerRef: gp.LocalObjectRef{Name: "new"}, BackupRef: &gp.LocalObjectRef{Name: backup.Name}},
				Status: gp.RestoreStatus{SnapshotID: "snapshot", Phase: gp.RestorePhaseRunning},
			}
			switch state {
			case "copied content", "unapproved mods", "unapproved pack", "source pack request":
				tmpl.Spec.Capabilities = &gp.CapabilitiesSpec{Mods: &gp.ModsSpec{
					Registry: &gp.ModRegistrySpec{Providers: []gp.ModProvider{{Provider: "modrinth", Modpacks: &gp.ModpackSpec{RefEnv: "PACK"}}}},
				}}
				tmpl.Spec.ConfigSchema = []gp.ConfigField{{Name: "collection", EnvName: "PACK"}}
				gs.Spec.Env = []corev1.EnvVar{
					{Name: "MOTD", Value: "keep"},
					{Name: "PACK", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "do-not-copy"}, Key: "pack",
					}}},
					{Name: "PORT", Value: "1234"},
				}
				gs.Spec.Modpack = &gp.GameServerModpackSpec{
					ModpackRef:  gp.ModpackRef{Provider: "modrinth", Project: "chosen", Version: "v2"},
					BackupFirst: true, RequestID: "11111111111111111111111111111111",
				}
				gs.Spec.Mods = &gp.GameServerModsSpec{IDs: []gp.ModRef{{ID: "123"}, {ID: "456"}}}
				gs.Annotations[modpackBackupDestinationName], gs.Annotations[modpackBackupDestinationUID] = "old", "old-secret"
				if state != "unapproved mods" {
					rs.Annotations[accessModIDs] = "approved"
				}
				if state == "source pack request" {
					rs.Annotations[accessModpackRequestID] = gs.Spec.Modpack.RequestID
				} else if state != "unapproved pack" {
					rs.Annotations[accessModpackRequestID] = "22222222222222222222222222222222"
				}
			case "blank source revision":
				gs.Annotations[effectiveTemplateAnnotation] = ""
			case "raw override only", "legacy configuration", "append override":
				ids := &gp.ModIDListSpec{Env: "MOD_IDS"}
				tmpl.Spec.Capabilities = &gp.CapabilitiesSpec{Mods: &gp.ModsSpec{IDList: ids}}
				if state == "legacy configuration" {
					tmpl.Spec.ConfigSchema = []gp.ConfigField{{Name: "workshop", EnvName: ids.Env}}
					gs.Spec.Config = map[string]string{"workshop": "987"}
				} else {
					gs.Spec.Env = []corev1.EnvVar{{Name: ids.Env, Value: " -mods=987"}}
					if state == "append override" {
						ids.Mode, ids.Format = "append", " -mods={{ids}}"
						gs.Spec.Mods = &gp.GameServerModsSpec{IDs: []gp.ModRef{{ID: "321"}}}
						rs.Annotations[accessModIDs] = "approved"
					}
				}
			case "raw rcon":
				tmpl.Spec.RCON = &gp.RCONSpec{PasswordEnv: "ADMIN_KEY"}
				gs.Spec.Env = []corev1.EnvVar{{Name: "ADMIN_KEY", Value: "source-only"}}
			case "raw password":
				tmpl.Spec.ConfigSchema = []gp.ConfigField{{Name: "password", Type: "password", EnvName: "KEY"}}
				gs.Spec.Env = []corev1.EnvVar{{Name: "KEY", Value: "source-only"}}
			case "portal alias", "rcon alias", "shared tunnel", "reserved tunnel":
				const name = "protected-input"
				gs.Spec.Env = []corev1.EnvVar{serverCredentialInput(name)}
				switch state {
				case "portal alias":
					portalCredentials(tmpl, name)
				case "rcon alias":
					tmpl.Spec.RCON = &gp.RCONSpec{PasswordSecretRef: &gp.SecretKeySelector{Name: name, Key: "password"}}
				case "shared tunnel":
					gs.Spec.Networking.Tunnel = &gp.GameServerTunnel{CredentialsSecretRef: &gp.SecretNameRef{Name: name}}
				case "reserved tunnel":
					gs.Spec.Env = nil
					gs.Spec.Networking.Tunnel = &gp.GameServerTunnel{CredentialsSecretRef: &gp.SecretNameRef{Name: "gameplane-sftp-service-token"}}
				}
			case "missing snapshot UID":
				delete(rs.Annotations, accessSnapshotUID)
			case "replaced snapshot":
				snapshot.UID = "new"
			case "changed backup":
				rs.Annotations[accessBackupUID] = "old"
			case "missing creator":
				delete(rs.Annotations, accessCreatorID)
			case "invalid creator":
				rs.Annotations[accessCreatorID] = "0"
			case "no policy":
				gs.Spec.BackupPolicy = nil
				delete(rs.Annotations, accessDestinationUID)
			case "missing approval":
				delete(rs.Annotations, accessDestinationUID)
			case "changed destination":
				secret.UID = "other"
			case "extra approval":
				gs.Spec.BackupPolicy = nil
			case "invalid source":
				rs.Annotations[accessSourceGeneration] = "1"
			case "repository as environment":
				secret.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}
				gs.Spec.Env = []corev1.EnvVar{{Name: "DATA", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: secret.Name}, Key: "password",
				}}}}
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(gs, tmpl, backup, rs, secret, snapshot).WithStatusSubresource(rs, gs, backup).
				WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if server, ok := obj.(*gp.GameServer); ok {
						server.UID = "fresh-server-uid"
					}
					return cl.Create(ctx, obj, opts...)
				}}).Build()
			r := RestoreReconciler{Client: cl, APIReader: cl, Scheme: scheme}
			if err := cl.Get(ctx, client.ObjectKeyFromObject(rs), rs); err != nil {
				t.Fatal(err)
			}
			if _, err := r.reconcileVolumeSnapshotRestore(ctx, rs, backup); err != nil {
				t.Fatal(err)
			}
			var got gp.GameServer
			err := cl.Get(ctx, client.ObjectKey{Namespace: provNS, Name: "new"}, &got)
			if state != "valid" && state != "no policy" && state != "copied content" {
				if !apierrors.IsNotFound(err) || rs.Status.Phase != gp.RestorePhaseFailed {
					t.Fatalf("unreviewed target created or restore not failed: %v, %+v", err, rs.Status)
				}
				return
			}
			if err != nil {
				t.Fatalf("target missing: %v status=%+v", err, rs.Status)
			}
			if state == "copied content" {
				if err := cl.Delete(ctx, gs); err != nil {
					t.Fatal(err)
				}
				if err := cl.Delete(ctx, tmpl); err != nil {
					t.Fatal(err)
				}
				checkRestoredContent(t, &r, rs, &got)
			}
			capture := got.Spec.Capture
			if got.Annotations["gameplane.local/owner-id"] != "145" || got.Annotations["gameplane.local/owner"] != "restorer" ||
				got.Annotations["gameplane.local/collaborators"] != "" || got.Annotations[accessSourceServerUID] != "" ||
				got.Annotations[accessCreatorID] != "" || got.Annotations[accessCreatorName] != "" {
				t.Fatalf("snapshot ownership did not start with its creator: %+v", got.Annotations)
			}
			if got.Annotations[accessSnapshotUID] != string(snapshot.UID) || got.Annotations[accessBackupUID] != string(backup.UID) {
				t.Fatalf("restored server lost snapshot identity: %v", got.Annotations)
			}
			if capture == nil || capture.Enabled || capture.NodeDiagnostic || capture.RetentionSeconds == nil || *capture.RetentionSeconds != ttl {
				t.Fatalf("incorrect capture settings: %+v", capture)
			}
			if got.Annotations[accessDestinationUID] != rs.Annotations[accessDestinationUID] {
				t.Fatalf("destination from source: %v", got.Annotations)
			}
			if state == "valid" && (got.Spec.BackupPolicy == nil || got.Spec.BackupPolicy.RepoRef.Name != secret.Name) {
				t.Fatal("reviewed destination was copied or lost")
			}
			var credentials corev1.SecretList
			if err := cl.List(ctx, &credentials); err != nil || len(credentials.Items) != 1 {
				t.Fatalf("unexpected credential copy: %d, err=%v", len(credentials.Items), err)
			}
			if err := r.ensureRestoredRefsFromSpec(ctx, &got); err != nil {
				t.Fatalf("resume rejected approved server: %v", err)
			}
			if state == "valid" {
				if err := cl.Get(ctx, client.ObjectKeyFromObject(secret), secret); err != nil {
					t.Fatal(err)
				}
				delete(secret.Labels, backupDestinationLabel)
				if err := cl.Update(ctx, secret); err != nil {
					t.Fatal(err)
				}
				if err := r.ensureRestoredRefsFromSpec(ctx, &got); !errors.Is(err, errRefNotOwned) {
					t.Fatalf("accepted retired destination: %v", err)
				}
			}
		})
	}
}

func checkRestoredContent(t *testing.T, r *RestoreReconciler, rs *gp.Restore, got *gp.GameServer) {
	t.Helper()
	if len(got.Spec.Env) != 2 || got.Spec.Env[0].Name != "MOTD" || got.Spec.Env[0].Value != "keep" ||
		got.Spec.Env[1].Name != "PORT" || got.Spec.Env[1].Value != "1234" {
		t.Fatalf("unexpected restored environment: %+v", got.Spec.Env)
	}
	if err := r.copyRestoredTemplate(t.Context(), rs, got); err != nil {
		t.Fatalf("install original template after deleting source: %v", err)
	}
	if err := r.copyRestoredTemplate(t.Context(), rs, got); err != nil {
		t.Fatalf("recheck pinned template: %v", err)
	}
	for name, edit := range map[string]func(*gp.GameServer){
		"environment":  func(g *gp.GameServer) { g.Spec.Env = append(g.Spec.Env, corev1.EnvVar{Name: "PACK", Value: "other"}) },
		"config":       func(g *gp.GameServer) { g.Spec.Config = map[string]string{"collection": "other"} },
		"revision":     func(g *gp.GameServer) { g.Annotations[effectiveTemplateAnnotation] = "other" },
		"missing plan": func(g *gp.GameServer) { delete(g.Annotations, restoreTemplateAnnotation) },
	} {
		next := got.DeepCopy()
		edit(next)
		if err := r.copyRestoredTemplate(t.Context(), rs, next); !errors.Is(err, errLifecycleGenerationChanged) {
			t.Errorf("accepted modified %s before initial startup: %v", name, err)
		}
	}
	pack := got.Spec.Modpack
	if pack == nil || pack.Project != "chosen" || pack.Version != "v2" || pack.RequestID != rs.Annotations[accessModpackRequestID] ||
		pack.BackupFirst || got.Spec.Mods == nil || len(got.Spec.Mods.IDs) != 2 ||
		got.Spec.Mods.IDs[0].ID != "123" || got.Spec.Mods.IDs[1].ID != "456" {
		t.Fatalf("unexpected copied selection: %+v %+v", got.Spec.Mods, pack)
	}
	for _, key := range []string{accessModpackRequestID, accessModIDs, modpackBackupDestinationName, modpackBackupDestinationUID, restoreContentPlan} {
		if _, copied := got.Annotations[key]; copied {
			t.Fatalf("copied private control %s", key)
		}
	}
	if len(rs.Annotations[restoreContentPlan]) != 64 {
		t.Fatal("content plan missing from restore")
	}
	if err := r.checkSnapshotPlan(t.Context(), rs, got); err != nil {
		t.Fatalf("unchanged server rejected on retry: %v", err)
	}
	for name, edit := range map[string]func(*gp.GameServer){
		"project": func(g *gp.GameServer) { g.Spec.Modpack.Project = "other" },
		"backup":  func(g *gp.GameServer) { g.Spec.Modpack.BackupFirst = true },
		"request": func(g *gp.GameServer) { g.Spec.Modpack.RequestID = "" },
		"mods":    func(g *gp.GameServer) { g.Spec.Mods.IDs[0].ID = "other" },
		"absent":  func(g *gp.GameServer) { g.Spec.Mods = nil },
		"runtime": func(g *gp.GameServer) { g.Spec.Version = "other" },
	} {
		next := got.DeepCopy()
		edit(next)
		if err := r.checkSnapshotPlan(t.Context(), rs, next); !errors.Is(err, errRefNotOwned) {
			t.Errorf("accepted modified %s on retry: %v", name, err)
		}
	}
}

func TestSnapshotContentRequiresMatchingApprovals(t *testing.T) {
	rs := &gp.Restore{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{accessSourceServerUID: "source"}}}
	target := &gp.GameServer{}
	for _, tag := range []string{accessModIDs, accessModpackRequestID} {
		rs.Annotations[tag] = ""
		if _, err := snapshotContentPlan(rs, target); !errors.Is(err, errRefNotOwned) {
			t.Fatalf("unexpected approval %s accepted: %v", tag, err)
		}
		delete(rs.Annotations, tag)
	}
	for _, id := range []string{"", "abcd", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "0000000000000000000000000000000x"} {
		target.Spec.Modpack = &gp.GameServerModpackSpec{RequestID: id, ModpackRef: gp.ModpackRef{Provider: "modrinth", Project: "selected", Version: "v1"}}
		rs.Annotations[accessModpackRequestID] = id
		if _, err := snapshotContentPlan(rs, target); !errors.Is(err, errRefNotOwned) {
			t.Errorf("invalid pack approval %q accepted: %v", id, err)
		}
	}
	const fresh = "11111111111111111111111111111111"
	rs.Annotations[accessModpackRequestID], target.Spec.Modpack.RequestID = fresh, fresh
	first, err := snapshotContentPlan(rs, target)
	if err != nil || first == "" {
		t.Fatalf("missing pack-only plan: %v", err)
	}
	target.Spec.Mods = &gp.GameServerModsSpec{IDs: []gp.ModRef{}}
	if retry, err := snapshotContentPlan(rs, target); err != nil || first != retry {
		t.Fatalf("empty and absent mod lists produced different plans: %v", err)
	}
	target.Spec.Modpack.BackupFirst = true
	if err := prepareSnapshotCopy(&gp.Restore{}, target); err != nil || target.Spec.Modpack.BackupFirst || target.Spec.Modpack.RequestID != "" {
		t.Fatalf("direct restore inherited source operation: %+v, %v", target.Spec.Modpack, err)
	}
}

func TestRestoreReferenceCopyUsesLiveSource(t *testing.T) {
	ctx := t.Context()
	gs := provServerObj("source")
	target := provServerObj("target")
	target.Name = "new"
	scheme := scrapeScheme(t)
	secret := scheduledDestination()
	secret.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}
	stale := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
	secret.OwnerReferences = nil
	secret.UID = "different"
	direct := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
	r := RestoreReconciler{Client: stale, APIReader: direct, Scheme: scheme}
	plan := []refCopy{{Kind: secretRefKind, OrigName: secret.Name, CopyName: "copied"}}
	if err := r.ensureOwnedRefCopies(ctx, gs, target, plan); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("copied stale secret: %v", err)
	}
	if err := stale.Get(ctx, client.ObjectKey{Namespace: provNS, Name: "copied"}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Fatalf("unexpected copy: %v", err)
	}
}

func TestSnapshotPlanTiedToRestoredReferences(t *testing.T) {
	const src = "game-env"
	ctx := t.Context()
	target := provServerObj("target")
	dst := restoredRefName(target.Name, src)
	target.Spec.Env = []corev1.EnvVar{{Name: "VAR", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: dst}, Key: "token",
	}}}}
	r := &RestoreReconciler{}
	rs := &gp.Restore{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{accessSourceServerUID: "source", accessBackupUID: "backup", accessSnapshotUID: "snapshot"}}}
	target.Annotations = map[string]string{accessSnapshotUID: "snapshot", accessBackupUID: "backup"}
	copies := []refCopy{{Kind: secretRefKind, OrigName: src, CopyName: dst, OrigUID: "original-uid"}}
	digest, err := snapshotInputDigest(target, copies)
	if err != nil || digest == "" {
		t.Fatalf("input plan: %v", err)
	}
	rs.Annotations[restoreInputPlan] = digest
	for _, plan := range []string{"", "{", "null", "[]", `[{"kind":"ConfigMap","origName":"game-env","copyName":"` + dst + `"}]`,
		`[{"kind":"Secret","origName":"foreign","copyName":"` + dst + `"}]`,
		`[{"kind":"Secret","origName":"game-env","copyName":"other"}]`} {
		rs.Annotations["restore.gameplane.local/copy-plan"] = plan
		if err := r.checkSnapshotPlan(ctx, rs, target); !errors.Is(err, errRefNotOwned) {
			t.Fatalf("unsafe plan %s: %v", plan, err)
		}
	}
	rs.Annotations["restore.gameplane.local/copy-plan"] = `[{"kind":"Secret","origName":"game-env","copyName":"` + dst + `"}]`
	if err := r.checkSnapshotPlan(ctx, rs, target); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("accepted unbound source: %v", err)
	}
	rs.Annotations["restore.gameplane.local/copy-plan"] = `[{"kind":"Secret","origName":"game-env","copyName":"` + dst + `","origUid":"original-uid"}]`
	if err := r.checkSnapshotPlan(ctx, rs, target); err != nil {
		t.Fatal(err)
	}
	for _, alter := range []func(*gp.GameServer){
		func(g *gp.GameServer) { g.Spec.Env[0].Name = "OTHER" },
		func(g *gp.GameServer) { g.Spec.Env[0].ValueFrom.SecretKeyRef.Key = "other" },
		func(g *gp.GameServer) { g.Spec.Env = append(g.Spec.Env, serverCredentialInput(dst)) },
		func(g *gp.GameServer) {
			g.Spec.Env = nil
			g.Spec.Networking.Tunnel = &gp.GameServerTunnel{CredentialsSecretRef: &gp.SecretNameRef{Name: dst}}
		},
		func(g *gp.GameServer) { g.Spec.Image = "new-recipient" },
	} {
		next := target.DeepCopy()
		alter(next)
		if err := r.checkSnapshotPlan(ctx, rs, next); !errors.Is(err, errRefNotOwned) {
			t.Fatalf("accepted different use of a copied input: %v", err)
		}
	}
	delete(rs.Annotations, restoreInputPlan)
	if err := r.checkSnapshotPlan(ctx, rs, target); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("accepted missing input digest: %v", err)
	}
	rs.Annotations[restoreInputPlan] = digest
	target.Annotations[accessSnapshotUID] = "changed"
	if err := r.checkSnapshotPlan(ctx, rs, target); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("accepted changed snapshot: %v", err)
	}
	target.Annotations[accessSnapshotUID] = "snapshot"
	rs.Annotations[accessDestinationUID] = "added"
	if err := r.checkSnapshotPlan(ctx, rs, target); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("unexpected added destination: %v", err)
	}
}

func TestSnapshotCopyRewritesEachOriginalNameOnce(t *testing.T) {
	env := func(name string) corev1.EnvVar {
		return corev1.EnvVar{ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}}
	}
	spec := gp.GameServerSpec{Env: []corev1.EnvVar{env("first"), env("second"), env("first")}}
	rewriteRefs(&spec, []refCopy{
		{Kind: secretRefKind, OrigName: "first", CopyName: "second"}, {Kind: secretRefKind, OrigName: "second", CopyName: "third"},
	})
	for i, want := range []string{"second", "third", "second"} {
		if got := spec.Env[i].ValueFrom.SecretKeyRef.Name; got != want {
			t.Fatalf("rewrote element %d as %q, want %q", i, got, want)
		}
	}
}
