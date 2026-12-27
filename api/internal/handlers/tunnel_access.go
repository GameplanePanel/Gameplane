package handlers

import (
	"context"
	"net/http"
	"net/url"
	"reflect"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Keep the original binding across the separate Secret and GameServer
// operations. A new lookup by name cannot establish the same caller or UID.
type tunnelAccess struct {
	registry *kube.Registry
	client   *kube.Client
	binding  access.Binding
	checked  *unstructured.Unstructured
}

func (h *tunnelCredsHandler) target(w http.ResponseWriter, r *http.Request) (*tunnelAccess, bool) {
	k, ok := resolveAccessCluster(w, r, h.reg)
	if !ok {
		return nil, false
	}
	ns, ok := resolveNS(w, r)
	if !ok {
		return nil, false
	}
	b, ok := resourceServer(r, h.reg, k, ns, chi.URLParam(r, "name"))
	if !ok || !tunnelAllowed(r.Context(), b, r.Method) {
		accountDenied(w, r)
		return nil, false
	}
	t := &tunnelAccess{registry: h.reg, client: k, binding: b}
	obj := b.Server.Object
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		http.Error(w, "invalid credential identity", http.StatusBadRequest)
		return nil, false
	}
	if query.Has("expectedUid") && (len(query["expectedUid"]) != 1 || query.Get("expectedUid") != string(obj.GetUID())) ||
		obj.GetResourceVersion() == "" || !t.current(r, obj) {
		http.NotFound(w, r)
		return nil, false
	}
	if rv := query["resourceVersion"]; (len(rv) != 0 || len(r.Header.Values(settingsRevisionHeader)) != 0) &&
		(len(rv) != 1 || !matchesSettingsVersion(r, b, rv[0])) {
		http.Error(w, "server changed; refresh the settings", http.StatusConflict)
		return nil, false
	}
	return t, true
}

// Reload the initiating credential and operation, including the original
// client pin. The template may redirect a Secret without a GameServer edit.
func (t *tunnelAccess) current(r *http.Request, expected *unstructured.Unstructured) bool {
	current, ok := currentResourceServer(r, t.registry, t.client, t.binding)
	if !ok || !canConditionServer(current.Server.Object) || !sameModInputs(expected, current.Server.Object) ||
		expected.GetResourceVersion() != "" && current.Server.Object.GetResourceVersion() != expected.GetResourceVersion() &&
			(hasSettingsPrecondition(r) || !onlyAgentHeartbeatChanged(expected, current.Server.Object)) {
		return false
	}
	before, live := credentialTemplate(t.binding.Server), credentialTemplate(current.Server)
	if before == nil || live == nil || before.GetUID() != live.GetUID() ||
		expected.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation] != current.Server.Object.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation] ||
		!reflect.DeepEqual(before.Object["spec"], live.Object["spec"]) || !tunnelAllowed(r.Context(), current, r.Method) {
		return false
	}
	t.checked = current.Server.Object
	return true
}

func tunnelAllowed(ctx context.Context, b access.Binding, method string) bool {
	op := sa.Operation{Transport: "HTTP", Name: method + " /servers/{name}:tunnel-credentials"}
	rq := access.Request{Operation: op}
	switch method {
	case http.MethodGet:
		rq.Action = "settings.networking.view"
		rq.Selector.Field = "tunnel.credentials"
	case http.MethodPut:
		rq.Action = "tunnelCredentials.replace"
	case http.MethodDelete:
		rq.Action = "tunnelCredentials.remove"
	default:
		return false
	}
	actor := auth.UserFromContext(ctx)
	return actor != nil && actor.ID > 0 && actor.ID == b.Snapshot.UserID && (method == http.MethodGet || isPanelSession(ctx)) &&
		b.Snapshot.Decide(rq, b.Server.Gates(ctx)).Status == access.Permitted
}
