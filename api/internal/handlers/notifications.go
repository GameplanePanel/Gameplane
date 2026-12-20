package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	"github.com/GameplanePanel/gameplane/netguard"
)

// sinkSecretPrefix derives the managed Secret's name from the sink name.
// Kubernetes Secret names allow 253 chars, but the sink's configRef is
// validated as a DNS label (≤63), so the sink name itself is capped in
// putSinkSecret to keep the derived name referenceable.
const sinkSecretPrefix = "gameplane-notify-"

// MountNotifications exposes notification-sink operations under
// /admin/notifications. Sink CRUD stays in the config store
// (PUT /admin/config/notifications); this surface adds the test-send —
// which dials an external endpoint synchronously and so carries its own
// tight rate limit on top of the global mutation cap — and the managed
// credential Secret the Add-sink form writes values into.
func MountNotifications(r chi.Router, n *notify.Notifier, k *kube.Client, controlNS string) {
	h := notificationsHandler{k: k, ns: controlNS, notifier: n}
	r.With(auth.NotifyTestLimiter.Middleware).
		Post("/admin/notifications/sinks/{name}/test", func(w http.ResponseWriter, req *http.Request) {
			authorize := func(ctx context.Context) error {
				if !currentCredentialTarget(ctx, k) || !n.UsesCredentials(access.RuntimeFrom(ctx).Store, k, controlNS) ||
					!rbac.SectionAllowed(currentSettingsActor(ctx, nil), "notifications", "test") {
					return errSectionCredential
				}
				return nil
			}
			err := authorize(req.Context())
			if err == nil {
				err = n.DeliverTestWhen(req.Context(), chi.URLParam(req, "name"), authorize)
			}
			switch {
			case errors.Is(err, errSectionCredential):
				accountDenied(w, req)
			case err == nil:
				writeJSON(w, map[string]any{"delivered": true})
			case errors.Is(err, notify.ErrUnknownSink):
				httperr.WriteCode(w, req, http.StatusNotFound, err)
			case errors.Is(err, notify.ErrSinkNotConfigured):
				httperr.WriteCode(w, req, http.StatusUnprocessableEntity, err)
			default:
				// Lookup errors include hidden Secret references and delivery
				// failures may include recipients or a remote server's reply.
				http.Error(w, "notification test delivery failed", http.StatusBadGateway)
			}
		})
	r.Put("/admin/notifications/sinks/{name}/secret", h.putSecret)
	r.Delete("/admin/notifications/sinks/{name}/secret", h.deleteSecret)
}

type notificationsHandler struct {
	k        *kube.Client
	ns       string
	notifier *notify.Notifier
}

// sinkSecretBody carries the credential material for one sink, keyed by
// kind. Empty SMTP passwords preserve a hidden password only when the
// delivery settings match. Removal uses the dedicated DELETE operation.
type sinkSecretBody struct {
	Kind string `json:"kind"`

	// discord | slack | webhook | ntfy
	URL string `json:"url,omitempty"`
	// discord | slack | webhook: verbatim Authorization header value.
	Authorization string `json:"authorization,omitempty"`
	// ntfy: access token, stored as "Authorization: Bearer <token>".
	Token string `json:"token,omitempty"`

	// smtp
	Host     string `json:"host,omitempty"`
	Port     string `json:"port,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	TLS      string `json:"tls,omitempty"` // starttls (default) | implicit | none
}

// sinkSecretData validates b for its kind and returns the exact Secret
// key set the notify package's delivery paths read.
func sinkSecretData(b sinkSecretBody) (map[string]string, error) {
	// Decoding into a union of all sink fields must not silently discard a
	// credential meant for another kind or replace it with a placeholder.
	if redactedCredential(b.Username, b.Password, b.Token, b.Host, b.From, b.To, b.Port) ||
		redactedCredential(strings.Fields(b.Authorization)...) {
		return nil, errors.New("a redacted notification credential cannot be saved")
	}
	wrongFields := errors.New("supply only fields for the selected sink kind")
	switch b.Kind {
	case "discord", "slack", "webhook", "ntfy":
		// Sink URLs carry the Authorization value, ntfy token or a capability
		// token in the path. Always check the transport before the fields.
		if err := netguard.RequireHTTPS(b.URL); err != nil {
			return nil, errors.New("url must be an https URL")
		}
		if b.Host != "" || b.Port != "" || b.Username != "" || b.Password != "" || b.From != "" || b.To != "" || b.TLS != "" {
			return nil, wrongFields
		}
		if b.Kind == "ntfy" && b.Authorization != "" || b.Kind != "ntfy" && b.Token != "" {
			return nil, wrongFields
		}
		authorization := b.Authorization
		if b.Token != "" {
			authorization = "Bearer " + b.Token
		}
		return map[string]string{"url": b.URL, "authorization": authorization}, nil
	case "smtp":
		if b.URL != "" || b.Authorization != "" || b.Token != "" {
			return nil, wrongFields
		}
		if b.Host == "" || b.From == "" || b.To == "" {
			return nil, errors.New("host, from and to are required for smtp")
		}
		if b.TLS != "" && b.TLS != "starttls" && b.TLS != "implicit" && b.TLS != "none" {
			return nil, errors.New("tls must be starttls, implicit or none")
		}
		return map[string]string{
			"host": b.Host, "port": b.Port,
			"username": b.Username, "password": b.Password,
			"from": b.From, "to": b.To, "tls": b.TLS,
		}, nil
	default:
		return nil, errors.New("unknown sink kind")
	}
}

var errFreshSMTPPassword = errors.New("supply a new SMTP password before changing delivery settings")

func prepareSinkUpdate(existing *corev1.Secret, data map[string]string) error {
	if existing.Labels[ManagedByLabel] != managedByValue || existing.DeletionTimestamp != nil {
		return errNotManagedSecret
	}
	old := func(key string) string {
		value, _ := secretField(existing, key)
		return value
	}
	if data["host"] == "" || data["password"] != "" || old("password") == "" {
		return nil
	}
	oldPort, oldTLS := notify.SMTPTransport(old("port"), old("tls"))
	port, tls := notify.SMTPTransport(data["port"], data["tls"])
	if port != oldPort || tls != oldTLS {
		return errFreshSMTPPassword
	}
	for _, key := range []string{"host", "username", "from", "to"} {
		if old(key) != data[key] {
			return errFreshSMTPPassword
		}
	}
	delete(data, "password")
	return nil
}

func (h notificationsHandler) putSecret(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	if !dnsLabelRE.MatchString(name) {
		httperr.WriteMessage(w, req, messages.New("server.notifications.sink_name_not_dns_label", nil))
		return
	}
	secretName := sinkSecretPrefix + name
	if len(secretName) > 63 {
		httperr.WriteCode(w, req, http.StatusUnprocessableEntity, fmt.Errorf("sink name too long: %q must fit a DNS label with the %q prefix", name, sinkSecretPrefix))
		return
	}
	var body sinkSecretBody
	if !strictjson.DecodeNonNullBody(w, req, &body, 1<<20) {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return
	}
	data, err := sinkSecretData(body)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusUnprocessableEntity, err)
		return
	}
	credentialEndpoint{k: h.k, ns: h.ns, section: "notifications", key: name, sinkKind: body.Kind, notifier: h.notifier}.mutate(w, req, data)
}

func (h notificationsHandler) deleteSecret(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	if !dnsLabelRE.MatchString(name) {
		httperr.WriteMessage(w, req, messages.New("server.notifications.sink_name_not_dns_label", nil))
		return
	}
	credentialEndpoint{k: h.k, ns: h.ns, section: "notifications", key: name, notifier: h.notifier}.mutate(w, req, nil)
}
