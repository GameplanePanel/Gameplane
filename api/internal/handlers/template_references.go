package handlers

import (
	"context"
	"os"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A catalog alias change may affect every unpinned instance. The operator
// independently verifies the credential before it assembles each workload.
func templateLinksSafe(ctx context.Context, k *kube.Client, name string, before, after templateInputs) bool {
	if !before.holdsCredentials() && !after.holdsCredentials() && len(after.envRefs) == 0 {
		return true
	}
	if k == nil || k.Dynamic == nil || name == "" || !after.validReferences() {
		return false
	}
	opts := metav1.ListOptions{Limit: fleetPageSize}
	seen := map[string]bool{}
	for {
		rows, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(metav1.NamespaceAll).List(ctx, opts)
		if err != nil || rows == nil || ctx.Err() != nil {
			return false
		}
		for i := range rows.Items {
			gs := &rows.Items[i]
			if strAt(gs, "spec", "templateRef", "name") != name {
				continue
			}
			if gs.GetUID() == "" || gs.GetName() == "" || gs.GetNamespace() == "" {
				return false
			}
			if gs.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation] == "" && (before.hasServerCredential(gs) || after.hasServerCredential(gs)) {
				return false
			}
			if !after.checkReferences(ctx, k, gs) {
				return false
			}
		}
		opts.Continue = rows.GetContinue()
		if opts.Continue == "" {
			return true
		}
		if seen[opts.Continue] {
			return false
		}
		seen[opts.Continue] = true
	}
}

func (in templateInputs) hasServerCredential(gs *unstructured.Unstructured) bool {
	env, _, envErr := unstructured.NestedSlice(gs.Object, "spec", "env")
	cfg, _, cfgErr := unstructured.NestedMap(gs.Object, "spec", "config")
	if envErr != nil || cfgErr != nil {
		return true
	}
	for _, raw := range env {
		row, _ := raw.(map[string]any)
		name, _ := row["name"].(string)
		if name == "" || in.rules.secretEnv[name] && (row["valueFrom"] != nil || row["value"] != nil && row["value"] != "") {
			return true
		}
	}
	for key, value := range cfg {
		if value != nil && value != "" && in.rules.password[key] {
			return true
		}
	}
	return false
}

func (in templateInputs) validReferences() bool {
	seen := map[string]bool{}
	for _, name := range in.links {
		if name == "" || seen[name] || in.envRefs[name] || serviceCredential(name, "", nil) {
			return false
		}
		seen[name] = true
	}
	for name := range in.envRefs {
		if serviceCredential(name, "", nil) {
			return false
		}
	}
	return true
}

func (in templateInputs) checkReferences(ctx context.Context, k *kube.Client, gs *unstructured.Unstructured) bool {
	if len(in.links) == 0 && len(in.envRefs) == 0 {
		return true
	}
	if k.Typed == nil {
		return false
	}
	env, _, err := unstructured.NestedSlice(gs.Object, "spec", "env")
	if err != nil {
		return false
	}
	envNames := map[string]bool{}
	for _, raw := range env {
		m, _ := raw.(map[string]any)
		ref, _, err := unstructured.NestedString(m, "valueFrom", "secretKeyRef", "name")
		if err != nil {
			return false
		}
		envNames[ref] = true
	}
	canRead := func(purpose, name string) bool {
		rcon := purpose == "rcon"
		generated := rcon && name == gs.GetName()+"-rcon"
		if name == gs.GetName()+"-tunnel-auth" || name == strAt(gs, "spec", "networking", "tunnel", "credentialsSecretRef", "name") ||
			name == strAt(gs, "spec", "backupPolicy", "repoRef", "name") || !generated && sa.ServerCredentialReserved(gs.GetName(), name) ||
			purpose != "env" && envNames[name] {
			return false
		}
		secret, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return !rcon
		}
		if err != nil || secret == nil || secret.Name != name || secret.Namespace != gs.GetNamespace() || secret.UID == "" || secret.DeletionTimestamp != nil ||
			serviceCredential(name, string(secret.Type), secret.Labels) {
			return false
		}
		switch purpose {
		case "env":
			return !sa.HasRCONGrant(secret.Annotations) && soleServerOwner(secret, gs.GetName(), gs.GetUID())
		case "rcon":
			return in.rconKey != "" && secret.Annotations["gameplane.local/rcon-server-"+string(gs.GetUID())] == in.rconKey &&
				(len(secret.OwnerReferences) == 0 || generated && soleServerOwner(secret, gs.GetName(), gs.GetUID()))
		default:
			return sa.ProviderSecretAllowed(name, string(secret.Type), secret.Labels, secret.Annotations, len(secret.OwnerReferences), os.Getenv("GAMEPLANE_SFTP_HOST_KEY_SECRET"))
		}
	}
	for purpose, name := range in.links {
		if !canRead(purpose, name) {
			return false
		}
	}
	for name := range in.envRefs {
		if !canRead("env", name) {
			return false
		}
	}
	return true
}
