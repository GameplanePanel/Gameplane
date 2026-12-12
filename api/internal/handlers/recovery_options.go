package handlers

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// GitOps installations may grant get on named repositories without list.
// Only a complete list can establish the implicit first repository.
func recoveryDestinations(ctx context.Context, k *kube.Client, b access.Binding, ref string) (map[string]string, string, error) {
	approved := strAt(b.Server.Object, "spec", "backupPolicy", "repoRef", "name")
	options := map[string]string{}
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
			if s.Name == ref && s.UID != "" && s.DeletionTimestamp == nil && s.Labels[destinationLabel] == "true" {
				options[s.Name] = string(s.UID)
			}
		}
		return options, approved, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("list backup destinations: %w", err)
	}
	var first string
	for _, s := range list.Items {
		if s.UID != "" && s.DeletionTimestamp == nil && s.Labels[destinationLabel] == "true" {
			options[s.Name] = string(s.UID)
			if first == "" || s.Name < first {
				first = s.Name
			}
		}
	}
	if approved == "" {
		approved = first
	}
	return options, approved, nil
}

// recoveryOptions lists destination names that this server can use. Repository
// locations and credentials belong to the separately authorized fleet editor.
func (h settingsAccess) recoveryOptions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, ok := access.ServerFrom(ctx)
	if !ok || r.URL.Query().Get("expectedUid") != b.Server.Target.UID {
		http.NotFound(w, r)
		return
	}
	t := b.Server.Target
	k, ok := h.reg.Get(t.Cluster)
	if !ok || k.Typed == nil {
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
	if !b.Snapshot.HasFleet("destinations:manage") {
		selected, err := selectedUIDs(ctx, access.RuntimeFrom(ctx), auth.UserFromContext(ctx), t.Cluster, t.Namespace, "destinations:use")
		if err != nil {
			http.Error(w, "recovery destinations unavailable", http.StatusServiceUnavailable)
			return
		}
		names = slices.DeleteFunc(names, func(name string) bool { return name != approved && !selected[options[name]] })
	}
	writeJSON(w, names)
}
