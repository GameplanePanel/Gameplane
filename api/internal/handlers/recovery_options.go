package handlers

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func eligibleRepository(s *corev1.Secret, namespace string) bool {
	if s == nil || !isDestination(s) || s.Namespace != namespace || s.Name == "" || s.UID == "" || s.DeletionTimestamp != nil ||
		!hasSecretKey(s, "repo") || !hasSecretKey(s, "password") {
		return false
	}
	return !isSFTPURL(destinationRepo(s)) || hasSecretKey(s, destinationSSHKeyKey) && hasSecretKey(s, destinationKnownHostsKey)
}

func listedRepositories(list *corev1.SecretList, namespace string) (map[string]string, string, error) {
	if list == nil || list.Continue != "" || list.RemainingItemCount != nil && *list.RemainingItemCount != 0 {
		return nil, "", fmt.Errorf("incomplete backup destination list")
	}
	seen := make(map[string]bool, len(list.Items))
	options := make(map[string]string)
	var first string
	for i := range list.Items {
		s := &list.Items[i]
		if seen[s.Name] {
			return nil, "", fmt.Errorf("ambiguous backup destination list")
		}
		seen[s.Name] = true
		if !eligibleRepository(s, namespace) {
			continue
		}
		options[s.Name] = string(s.UID)
		if first == "" || s.Name < first {
			first = s.Name
		}
	}
	return options, first, nil
}

type repositorySelection struct {
	name, pin        string
	pinned, explicit bool
}

// A malformed policy or a dangling pin must never select the default.
// Returning a pinned empty UID guarantees no live Secret can match it.
func repositoryPolicy(server *unstructured.Unstructured) repositorySelection {
	name := strAt(server, "spec", "backupPolicy", "repoRef", "name")
	_, present, err := unstructured.NestedFieldNoCopy(server.Object, "spec", "backupPolicy")
	pin, pinned, pinErr := unstructured.NestedString(server.Object, "metadata", "annotations", access.RecoveryDestinationUID)
	if err != nil || pinErr != nil {
		return repositorySelection{name, "", true, true}
	}
	return repositorySelection{name, pin, pinned, present || pinned}
}

// GitOps installations may grant get on named repositories without list.
// Only a complete list can establish the implicit first repository.
func recoveryDestinations(ctx context.Context, k *kube.Client, b access.Binding, ref string) (map[string]string, string, error) {
	var prior repositorySelection
	existing := b.Server.Target.UID != "" && b.Server.Object != nil
	if existing {
		prior = repositoryPolicy(b.Server.Object)
	}
	approved := prior.name
	options := map[string]string{}
	// A replacement Secret cannot inherit an existing server's repository
	// approval. A future server has no policy or default to inherit.
	result := func() (map[string]string, string, error) {
		if prior.pinned && (prior.pin == "" || prior.pin != options[approved]) {
			delete(options, approved)
		}
		if options[approved] == "" {
			approved = ""
		}
		return options, approved, nil
	}
	secrets := k.Typed.CoreV1().Secrets(b.Server.Target.Namespace)
	list, err := secrets.List(ctx, metav1.ListOptions{LabelSelector: destinationLabel + "=true"})
	if apierrors.IsForbidden(err) {
		if ref == "" {
			ref = approved
		}
		if ref != "" {
			s, err := secrets.Get(ctx, ref, metav1.GetOptions{})
			if err != nil {
				return nil, "", fmt.Errorf("read named backup destination: %w", err)
			}
			if eligibleRepository(s, b.Server.Target.Namespace) && s.Name == ref {
				options[s.Name] = string(s.UID)
			}
		}
		return result()
	}
	if err != nil {
		return nil, "", fmt.Errorf("list backup destinations: %w", err)
	}
	options, first, err := listedRepositories(list, b.Server.Target.Namespace)
	if err != nil {
		return nil, "", err
	}
	if existing && !prior.explicit {
		approved = first
	}
	return result()
}

func managesRepositories(s access.Snapshot) bool {
	return s.HasFleet("destinations:manage") && s.HasFleet("destinations:read")
}

// A Restic recovery point contains the destination's current data. Its
// repository must come from the destination, never from the input Backup.
// The target operator knows whether recovery points are enabled. An explicit
// empty pair makes absence verifiable and disallows a later default change.
func stampRecoveryPoint(ctx context.Context, k *kube.Client, dst access.Binding, restore *unstructured.Unstructured) {
	name, uid := recoveryPointDestination(ctx, k, dst)
	pins := restore.GetAnnotations()
	if pins == nil {
		pins = make(map[string]string)
	}
	pins["gameplane.local/access-recovery-point-name"] = name
	pins["gameplane.local/access-recovery-point-uid"] = uid
	restore.SetAnnotations(pins)
}

func recoveryPointDestination(ctx context.Context, k *kube.Client, dst access.Binding) (string, string) {
	server := dst.Server.Object
	ns := dst.Server.Target.Namespace
	if k == nil || k.Typed == nil || server == nil || dst.Server.Target.UID == "" {
		return "", ""
	}
	secrets := k.Typed.CoreV1().Secrets(ns)
	prior := repositoryPolicy(server)
	if prior.explicit {
		if prior.name == "" || prior.pinned && prior.pin == "" {
			return "", ""
		}
		repo, err := secrets.Get(ctx, prior.name, metav1.GetOptions{})
		if err != nil || !eligibleRepository(repo, ns) || repo.Name != prior.name || prior.pinned && string(repo.UID) != prior.pin {
			return "", ""
		}
		return prior.name, string(repo.UID)
	}
	list, err := secrets.List(ctx, metav1.ListOptions{LabelSelector: destinationLabel + "=true"})
	if err != nil {
		return "", ""
	}
	options, first, err := listedRepositories(list, ns)
	if err != nil {
		return "", ""
	}
	return first, options[first]
}

type destinationReference struct {
	Name     string `json:"name"`
	UID      string `json:"uid"`
	Approved bool   `json:"approved,omitempty"`
}

// recoveryOptions lists destination names that this server can use. Repository
// locations and credentials belong to the separately authorized fleet editor.
func (h settingsAccess) recoveryOptions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, ok := h.boundServer(r)
	expected := r.URL.Query()["expectedUid"]
	if !ok || !isPanelSession(ctx) || len(expected) != 1 || expected[0] == "" || expected[0] != b.Server.Target.UID {
		http.NotFound(w, r)
		return
	}
	projection, references := r.URL.Query()["projection"]
	if references && (len(projection) != 1 || projection[0] != "references") {
		http.Error(w, "invalid recovery projection", http.StatusBadRequest)
		return
	}
	t := b.Server.Target
	k, ok := h.reg.Get(t.Cluster)
	if !ok || !workloadClientReady(k) || !workloadPolicyUnchanged(ctx, access.RuntimeFrom(ctx), b) {
		http.NotFound(w, r)
		return
	}
	job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"serverRef": map[string]any{"name": t.Name}}}}
	if !recoveryAllowed(ctx, b, "backups.create", access.Projection("backups.create"), job) {
		writeJSON(w, []string{})
		return
	}
	options, approved, err := recoveryDestinations(ctx, k, b, "")
	if err != nil {
		http.Error(w, "recovery destinations unavailable", http.StatusServiceUnavailable)
		return
	}
	names := make([]string, 0, len(options))
	for name := range options {
		names = append(names, name)
	}
	slices.Sort(names)
	live, current := refreshedServerBinding(ctx, k, b)
	if !current || repositoryPolicy(b.Server.Object) != repositoryPolicy(live.Server.Object) ||
		managesRepositories(b.Snapshot) && !managesRepositories(live.Snapshot) ||
		!recoveryAllowed(ctx, live, "backups.create", access.Projection("backups.create"), job) {
		http.NotFound(w, r)
		return
	}
	if !managesRepositories(b.Snapshot) {
		selected, err := selectedUIDs(ctx, access.RuntimeFrom(ctx), auth.UserFromContext(ctx), t.Cluster, t.Namespace, "destinations:use")
		if err != nil {
			http.Error(w, "recovery destinations unavailable", http.StatusServiceUnavailable)
			return
		}
		names = slices.DeleteFunc(names, func(name string) bool { return name != approved && !selected[options[name]] })
	}
	if references {
		out := make([]destinationReference, 0, len(names))
		for _, name := range names {
			out = append(out, destinationReference{Name: name, UID: options[name], Approved: name == approved})
		}
		writeJSON(w, out)
		return
	}
	writeJSON(w, names)
}
