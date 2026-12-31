package handlers

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// MountServerSecrets lists the Secrets an environment variable of one server
// can reference, with their key names. It never returns a value.
func MountServerSecrets(r chi.Router, reg *kube.Registry) {
	r.Get("/servers/{name}/secrets", serverSecretsHandler(reg))
}

// The middleware admits only callers with servers:write here, the permission
// PUT /servers/{name} needs. Changing the environment also needs the full
// view of the server, as checkServerFieldDiff requires.
func serverSecretsHandler(reg *kube.Registry) http.HandlerFunc {
	h := settingsAccess{reg: reg}
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		b, ok := h.boundServer(req)
		if !ok {
			http.NotFound(w, req)
			return
		}
		if !isPanelSession(ctx) || !b.Snapshot.HasFleet("servers:write") || !b.Snapshot.FullBaselineRead() {
			accountDenied(w, req)
			return
		}
		k, ok := reg.Get(b.Server.Target.Cluster)
		if !ok {
			http.NotFound(w, req)
			return
		}
		out := serverSecrets(ctx, k, b.Server)
		if !h.settingsCurrent(req, b) {
			http.NotFound(w, req)
			return
		}
		writeJSON(w, out)
	}
}

func serverSecrets(ctx context.Context, k *kube.Client, server access.Server) clusterChoices {
	ctx, cancel := context.WithTimeout(ctx, clusterChoiceTimeout)
	defer cancel()
	uses, ok := credentialUsesForTemplate(server.Object, server.Object, credentialTemplate(server))
	if !ok {
		return unavailableChoices(ctx, "server secrets", errors.New("unverified server template"))
	}
	var items []clusterChoice
	opts := metav1.ListOptions{Limit: clusterChoicePage}
	for {
		page, err := k.Typed.CoreV1().Secrets(server.Target.Namespace).List(ctx, opts)
		if err != nil {
			return unavailableChoices(ctx, "server secrets", fmt.Errorf("list secrets: %w", err))
		}
		for i := range page.Items {
			if sec := &page.Items[i]; environmentSecret(sec, server, uses) {
				items = append(items, clusterChoice{Name: sec.Name, Keys: slices.Sorted(maps.Keys(sec.Data))})
			}
		}
		opts.Continue = page.Continue
		if opts.Continue == "" || len(items) > clusterChoiceLimit {
			return listedChoices(items, opts.Continue != "")
		}
	}
}

// environmentSecret mirrors what validateServerReferences accepts for a new
// environment reference, so a listed Secret is never refused on save.
func environmentSecret(sec *corev1.Secret, server access.Server, uses serverCredentialUse) bool {
	owner := server.Object
	return soleServerOwner(sec, owner.GetName(), owner.GetUID()) && sec.Labels[destinationLabel] != "true" &&
		uses.permits(sec, string(sec.Type), owner.GetName(), false)
}
