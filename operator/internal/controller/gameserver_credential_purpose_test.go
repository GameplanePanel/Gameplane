package controller

import (
	"errors"
	"reflect"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func portalCredentials(tmpl *gp.GameTemplate, name string) {
	tmpl.Spec.Capabilities = &gp.CapabilitiesSpec{Mods: &gp.ModsSpec{Registry: &gp.ModRegistrySpec{
		Providers: []gp.ModProvider{{Provider: "factorio", CredentialsSecretRef: &gp.SecretNameRef{Name: name}}},
	}}}
}

func serverCredentialInput(name string) corev1.EnvVar {
	return corev1.EnvVar{Name: "APP_PASSWORD", ValueFrom: &corev1.EnvVarSource{
		SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "password"},
	}}
}

func TestPortalProjectionRequiresIndependentCredential(t *testing.T) {
	t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", "site-host-key")
	for _, state := range []string{"absent", "available", "owner", "provider", "service", "host", "backup", "tunnel", "rcon", "grant", "generated", "typed", "same-engine"} {
		t.Run(state, func(t *testing.T) {
			r, gs, tmpl := revisionFixture(t)
			sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: gs.Namespace, Name: "portal"}, Data: map[string][]byte{"token": []byte("credential")}}
			switch state {
			case "owner":
				sec.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}
			case "service":
				sec.Labels = map[string]string{"gameplane.local/auth-provider": "login"}
			case "host":
				sec.Name = "site-host-key"
			case "backup":
				gs.Spec.BackupPolicy = inlineServer().Spec.BackupPolicy
				sec.Name = gs.Spec.BackupPolicy.RepoRef.Name
			case "tunnel":
				gs.Spec.Networking.Tunnel = &gp.GameServerTunnel{CredentialsSecretRef: &gp.SecretNameRef{Name: sec.Name}}
			case "rcon":
				tmpl.Spec.RCON = &gp.RCONSpec{PasswordSecretRef: &gp.SecretKeySelector{Name: sec.Name, Key: "password"}}
			case "grant":
				sec.Annotations = map[string]string{"gameplane.local/rcon-server-old": "password"}
			case "generated":
				sec.Name = gs.Name + "-agent-tls"
			case "typed":
				sec.Type = corev1.SecretTypeTLS
			}
			portalCredentials(tmpl, sec.Name)
			providers := &tmpl.Spec.Capabilities.Mods.Registry.Providers
			switch state {
			case "provider":
				*providers = append(*providers, gp.ModProvider{Provider: "steam", CredentialsSecretRef: &gp.SecretNameRef{Name: sec.Name}})
			case "same-engine":
				*providers = append(*providers, gp.ModProvider{Provider: "factorio", CredentialsSecretRef: &gp.SecretNameRef{Name: "other"}})
			}
			if err := r.Update(t.Context(), gs); err != nil {
				t.Fatal(err)
			}
			if state != "absent" {
				if err := r.Create(t.Context(), sec); err != nil {
					t.Fatal(err)
				}
			}
			err := r.reconcileStatefulSet(t.Context(), gs, tmpl, nil, &materializedConfig{}, 1)
			allowed := state == "available" || state == "absent"
			if allowed && err != nil || !allowed && !errors.Is(err, errCredentialPurpose) {
				t.Fatalf("reconcile: %v", err)
			}
			var ss appsv1.StatefulSet
			if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &ss); allowed && err != nil || !allowed && !apierrors.IsNotFound(err) {
				t.Fatalf("unexpected pod template write: %v", err)
			}
		})
	}
}

func TestTunnelCannotConsumeAnotherComponentCredential(t *testing.T) {
	_, gs, tmpl := revisionFixture(t)
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-tunnel-auth", Namespace: gs.Namespace,
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}}}
	gs.Spec.Networking.Tunnel = &gp.GameServerTunnel{CredentialsSecretRef: &gp.SecretNameRef{Name: sec.Name}}
	if !eligibleTunnelSecret(sec, gs, tmpl) {
		t.Fatal("dedicated tunnel credential denied")
	}
	for _, state := range []string{"environment", "provider", "rcon", "gateway", "tls"} {
		credential, target, template := sec.DeepCopy(), gs.DeepCopy(), tmpl.DeepCopy()
		switch state {
		case "environment":
			target.Spec.Env = []corev1.EnvVar{serverCredentialInput(sec.Name)}
		case "provider":
			portalCredentials(template, sec.Name)
		case "rcon":
			template.Spec.RCON = &gp.RCONSpec{PasswordSecretRef: &gp.SecretKeySelector{Name: sec.Name}}
		case "gateway":
			credential.Labels = map[string]string{"gameplane.local/agent-gateway-credentials": "true"}
		case "tls":
			credential.Name = gs.Name + "-agent-tls"
			target.Spec.Networking.Tunnel.CredentialsSecretRef.Name = credential.Name
		}
		if eligibleTunnelSecret(credential, target, template) {
			t.Errorf("accepted %s credential", state)
		}
	}
}

func TestExternalConsoleGrantCannotReclassifyDestination(t *testing.T) {
	r, gs, _ := revisionFixture(t)
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "repo", Namespace: gs.Namespace,
		Labels:      map[string]string{backupDestinationLabel: "true"},
		Annotations: map[string]string{"gameplane.local/rcon-server-" + string(gs.UID): "password"}}}
	if err := r.Create(t.Context(), sec); err != nil {
		t.Fatal(err)
	}
	rc := resolvedRCON{external: true, secretName: sec.Name, secretKey: "password"}
	if err := r.reconcileExternalRCON(t.Context(), gs, rc); !errors.Is(err, errExternalRCONNotGranted) {
		t.Fatalf("backup credential accepted as console grant: %v", err)
	}
}

func TestPortalRevocationAllowsOnlyStopAndUsesLiveCredential(t *testing.T) {
	r, gs, tmpl := revisionFixture(t)
	ctx := t.Context()
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "portal", Namespace: gs.Namespace}}
	portalCredentials(tmpl, secret.Name)
	if err := r.Create(ctx, secret); err != nil {
		t.Fatal(err)
	}
	reconcile := func(n int32) error {
		return r.reconcileStatefulSet(ctx, gs, tmpl, nil, &materializedConfig{}, n)
	}
	read := func() appsv1.StatefulSet {
		t.Helper()
		var ss appsv1.StatefulSet
		if err := r.Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
			t.Fatal(err)
		}
		return ss
	}
	if err := reconcile(1); err != nil {
		t.Fatal(err)
	}
	before := read()
	secret.Labels = map[string]string{backupDestinationLabel: "true"}
	r.APIReader = fake.NewClientBuilder().WithScheme(r.Scheme).WithObjects(gs, secret).Build()
	tmpl.Spec.Image = "never-roll-out"
	if err := reconcile(1); !errors.Is(err, errCredentialPurpose) || read().ResourceVersion != before.ResourceVersion {
		t.Fatalf("updated workload using stale credentials: %v", err)
	}
	if err := reconcile(0); err != nil {
		t.Fatal(err)
	}
	after := read()
	if after.Spec.Replicas == nil || *after.Spec.Replicas != 0 || !reflect.DeepEqual(before.Spec.Template, after.Spec.Template) {
		t.Fatal("denied credential prevented a stop or allowed a rollout")
	}
	if err := reconcile(1); !errors.Is(err, errCredentialPurpose) {
		t.Fatalf("revoked credential allowed a restart: %v", err)
	}
}

func TestTemplateInputsCannotRepurposeServiceSecrets(t *testing.T) {
	for _, state := range []string{"app", "tunnel", "rcon", "provider", "reserved", "tls", "grant", "version"} {
		t.Run(state, func(t *testing.T) {
			r, gs, tmpl := revisionFixture(t)
			sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "key", Namespace: gs.Namespace,
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}}}
			ver := &gp.GameVersion{}
			switch state {
			case "tunnel":
				gs.Spec.Networking.Tunnel = &gp.GameServerTunnel{CredentialsSecretRef: &gp.SecretNameRef{Name: sec.Name}}
			case "rcon":
				tmpl.Spec.RCON = &gp.RCONSpec{PasswordSecretRef: &gp.SecretKeySelector{Name: sec.Name}}
			case "provider":
				portalCredentials(tmpl, sec.Name)
			case "reserved":
				sec.Name = gs.Name + "-rcon"
			case "tls":
				sec.Type = corev1.SecretTypeTLS
			case "grant":
				sec.Annotations = map[string]string{"gameplane.local/rcon-server-another": "password"}
			case "version":
				sec.Name = gs.Name + "-config"
			}
			if err := r.Create(t.Context(), sec); err != nil {
				t.Fatal(err)
			}
			if state == "version" {
				ver.Env = []corev1.EnvVar{serverCredentialInput(sec.Name)}
			} else {
				tmpl.Spec.Env = []corev1.EnvVar{serverCredentialInput(sec.Name)}
			}
			if err := r.validateTemplateEnvSources(t.Context(), gs, tmpl, ver); (err == nil) != (state == "app") {
				t.Fatalf("env validation: %v", err)
			}
			tmpl.Spec.Env = nil
			ver.Env = nil
			gs.Spec.Env = []corev1.EnvVar{serverCredentialInput(sec.Name)}
			if err := r.workloadCredentials(t.Context(), gs, tmpl, ver); (err == nil) != (state == "app") {
				t.Fatalf("direct input validation: %v", err)
			}
		})
	}
}
