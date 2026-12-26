package controller

import (
	"errors"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestGeneratedSecretRefusesConflictingWritersAndCleanup(t *testing.T) {
	scheme := scrapeScheme(t)
	for _, output := range []string{"config", "files", "rcon", "curseforge-key"} {
		for _, conflict := range []string{"unowned", "predecessor", "shared", "wrong-kind", "not-controller", "deleting", "service", "external", "typed", "tunnel", "backup", "env", "host-key", "missing-copy-label"} {
			if conflict == "missing-copy-label" && output != "curseforge-key" {
				continue
			}
			t.Run(output+"/"+conflict, func(t *testing.T) {
				gs, tmpl := rconConfigFixture()
				name := gs.Name + "-" + output
				sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
					Namespace: gs.Namespace, Name: name, UID: "existing", Labels: map[string]string{},
				}, Type: corev1.SecretTypeOpaque, Data: map[string][]byte{"marker": []byte("before")}}
				if err := controllerutil.SetControllerReference(gs, sec, scheme); err != nil {
					t.Fatal(err)
				}
				if output == "curseforge-key" {
					sec.Labels[curseforgeKeyCopyLabel] = "true"
				}
				switch conflict {
				case "unowned":
					sec.OwnerReferences = nil
				case "predecessor":
					sec.OwnerReferences[0].UID = "old"
				case "shared":
					sec.OwnerReferences = append(sec.OwnerReferences, metav1.OwnerReference{UID: "second", Name: "other"})
				case "wrong-kind":
					sec.OwnerReferences[0].Kind = "Backup"
				case "not-controller":
					sec.OwnerReferences[0].Controller = nil
				case "deleting":
					now := metav1.Now()
					sec.DeletionTimestamp = &now
					sec.Finalizers = []string{"test.gameplane.local/wait"}
				case "service":
					sec.Labels[backupDestinationLabel] = "true"
				case "external":
					sec.Annotations = map[string]string{"gameplane.local/rcon-server-" + string(gs.UID): "marker"}
				case "typed":
					sec.Type = corev1.SecretTypeBasicAuth
				case "tunnel":
					gs.Spec.Networking.Tunnel = &gp.GameServerTunnel{CredentialsSecretRef: &gp.SecretNameRef{Name: name}}
				case "backup":
					gs.Spec.BackupPolicy = &gp.InlineBackupPolicy{RepoRef: gp.SecretKeySelector{Name: name, Key: "marker"}}
				case "env":
					gs.Spec.Env = []corev1.EnvVar{{Name: "VALUE", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "marker"}}}}
				case "host-key":
					t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", name)
				case "missing-copy-label":
					delete(sec.Labels, curseforgeKeyCopyLabel)
				}
				cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sec).Build()
				r := &GameServerReconciler{Client: cl, Scheme: scheme}
				before := getGeneratedOutput(t, cl, sec)
				if err := driveGeneratedOutput(t, r, gs, tmpl, output, "rotate"); err == nil {
					t.Fatal("reused or overwrote unrelated Secret")
				}
				if err := driveGeneratedOutput(t, r, gs, tmpl, output, ""); err != nil {
					t.Fatal(err)
				}
				after := getGeneratedOutput(t, cl, sec)
				if !reflect.DeepEqual(before, after) {
					t.Fatal("changed an unrelated Secret during reconciliation or cleanup")
				}
			})
		}
	}
}

func getGeneratedOutput(t *testing.T, cl client.Client, sec *corev1.Secret) *corev1.Secret {
	t.Helper()
	var got corev1.Secret
	if err := cl.Get(t.Context(), client.ObjectKeyFromObject(sec), &got); err != nil {
		t.Fatal(err)
	}
	return &got
}

func driveGeneratedOutput(t *testing.T, r *GameServerReconciler, gs *gp.GameServer, tmpl *gp.GameTemplate, output, value string) error {
	t.Helper()
	mc := &materializedConfig{}
	if value != "" {
		mc.secretData = map[string][]byte{"secret": []byte(value)}
		mc.files = []renderedConfigFile{{key: "secret", content: []byte(value)}}
	}
	ctx := t.Context()
	switch output {
	case "config":
		return r.reconcileConfigSecret(ctx, gs, mc)
	case "files":
		return r.reconcileFilesSecret(ctx, gs, mc)
	case "rcon":
		if value == "" {
			return r.reconcileRCONSecret(ctx, gs, &gp.GameTemplate{})
		}
		gs.Spec.Config = map[string]string{"ADMIN": value}
		return r.reconcileRCONSecret(ctx, gs, tmpl)
	case "curseforge-key":
		if value == "" {
			return r.reconcileModpackKey(ctx, gs, tmpl)
		}
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: curseforgeKeySecretName(gs), Namespace: gs.Namespace}}
		return r.upsertCurseForgeKeyCopy(ctx, gs, sec, []byte(value))
	}
	t.Fatalf("unknown output %s", output)
	return nil
}

func TestGeneratedSecretLifecycleKeepsControllerAndPurpose(t *testing.T) {
	for output, key := range map[string]string{"config": "secret", "files": "secret", "rcon": "password", "curseforge-key": curseforgeKeyDataKey} {
		t.Run(output, func(t *testing.T) {
			gs, tmpl := rconConfigFixture()
			scheme := scrapeScheme(t)
			cl := fake.NewClientBuilder().WithScheme(scheme).Build()
			r := &GameServerReconciler{Client: cl, Scheme: scheme}
			sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-" + output, Namespace: gs.Namespace}}
			for _, value := range []string{"first", "changed", "changed", ""} {
				if err := driveGeneratedOutput(t, r, gs, tmpl, output, value); err != nil {
					t.Fatal(err)
				}
				if value == "" {
					if err := cl.Get(t.Context(), client.ObjectKeyFromObject(sec), sec); !apierrors.IsNotFound(err) {
						t.Fatalf("cleanup: %v", err)
					}
					continue
				}
				current := getGeneratedOutput(t, cl, sec)
				if !hasSoleController(current, gs, "GameServer") || current.Type != corev1.SecretTypeOpaque || string(current.Data[key]) != value {
					t.Fatal("failed to keep a private output current")
				}
			}
		})
	}
}

func TestAgentTLSRefusesSharedOrRepurposedSecret(t *testing.T) {
	cert, key, _, _ := agentOwnershipCA(t, "active")
	for _, scenario := range []string{"shared", "service", "console", "ca"} {
		t.Run(scenario, func(t *testing.T) {
			gs, _ := rconForeignFixture()
			sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: agentTLSSecretName(gs), Namespace: gs.Namespace}, Type: corev1.SecretTypeTLS}
			if err := controllerutil.SetControllerReference(gs, sec, scrapeScheme(t)); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "shared":
				sec.OwnerReferences = append(sec.OwnerReferences, metav1.OwnerReference{Name: "other", UID: "other"})
			case "service":
				sec.Labels = map[string]string{backupDestinationLabel: "true"}
			case "console":
				sec.Annotations = map[string]string{"gameplane.local/rcon-server-uid": "password"}
			case "ca":
				sec.Data = map[string][]byte{"ca.crt": cert, "ca.key": key}
			}
			r := agentOwnershipReconciler(t, cert, key, sec)
			if scenario == "ca" {
				r.AgentCASecretName = sec.Name
				r.AgentCASecretNamespace = gs.Namespace
			}
			before := getGeneratedOutput(t, r.Client, sec)
			if err := r.reconcileAgentTLS(t.Context(), gs); !errors.Is(err, errAgentTLSSecretNotOwned) {
				t.Fatalf("accepted conflicting agent Secret: %v", err)
			}
			if !reflect.DeepEqual(before, getGeneratedOutput(t, r.Client, sec)) {
				t.Fatal("mutated credential")
			}
		})
	}
}
