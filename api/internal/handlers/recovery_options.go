package handlers

import (
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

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
	secrets, err := k.Typed.CoreV1().Secrets(t.Namespace).List(ctx, metav1.ListOptions{LabelSelector: destinationLabel + "=true"})
	if err != nil {
		http.Error(w, "recovery destinations unavailable", http.StatusServiceUnavailable)
		return
	}
	options := map[string]string{}
	for _, s := range secrets.Items {
		if s.UID != "" && s.DeletionTimestamp == nil && s.Labels[destinationLabel] == "true" {
			options[s.Name] = string(s.UID)
		}
	}
	names := make([]string, 0, len(options))
	for name := range options {
		names = append(names, name)
	}
	slices.Sort(names)
	approved := strAt(b.Server.Object, "spec", "backupPolicy", "repoRef", "name")
	if approved == "" && len(names) > 0 {
		approved = names[0]
	}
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
