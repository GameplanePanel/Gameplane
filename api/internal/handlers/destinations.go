// Backup destinations are restic repositories the Backup/BackupSchedule
// CRDs reference by Secret name. They're modelled as plain Kubernetes
// Secrets labeled `gameplane.local/backup-destination=true` rather than a
// dedicated CRD — the on-disk shape is small (URL + password) and the
// generic CRD CRUD path doesn't cover core resources.
//
// The handler always reads/writes a *redacted* projection: the URL is
// visible (it's already shown in restic logs and BackupSchedule.spec),
// but the password value is never returned. Callers can verify a key
// exists via `hasPassword: true`; updating the password requires
// supplying a fresh value via POST.

package handlers

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// destinationLabel marks a Secret as a Gameplane backup destination. The
// agent never reads this label. The operator reads it only to decide
// whether any destination exists for a modpack removal or change backup
// (spec 035); otherwise it is a discovery hint for the API.
const destinationLabel = "gameplane.local/backup-destination"

// MountDestinations wires /backup-destinations onto the supplied router.
// Reads return a redacted projection (no secret values); writes accept
// {url, password} and persist them as Secret stringData.
func MountDestinations(r chi.Router, reg *kube.Registry) {
	h := destinationHandler{reg: reg}
	r.Route("/backup-destinations", func(r chi.Router) {
		r.Get("/", h.list)
		r.Post("/", h.create)
		r.Get("/{name}", h.get)
		r.Delete("/{name}", h.del)
	})
}

type destinationHandler struct {
	reg *kube.Registry
}

// destinationView is the public projection. Note password is absent;
// hasPassword is the read-side existence check.
type destinationView struct {
	Name        string `json:"name"`
	UID         string `json:"uid,omitempty"`
	URL         string `json:"url"`
	URLRedacted bool   `json:"urlRedacted,omitempty"`
	Version     string `json:"version,omitempty"`
	HasPassword bool   `json:"hasPassword"`
	// HasSSHKey reports that an sftp: destination holds its SSH private key
	// and known_hosts; neither value is ever returned.
	HasSSHKey bool `json:"hasSSHKey"`
	// HasCredentials reports stored S3, B2 or Azure credentials; their values
	// are never returned.
	HasCredentials bool   `json:"hasCredentials"`
	CreatedAt      string `json:"createdAt,omitempty"`
}

type destinationCreate struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Password string `json:"password"`
	// SSHPrivateKey and KnownHosts are required for an sftp: URL and refused
	// for any other kind (see validateDestinationSSH).
	SSHPrivateKey string `json:"sshPrivateKey,omitempty"`
	KnownHosts    string `json:"knownHosts,omitempty"`
	// Credentials are provider keys named as restic's environment variables
	// (AWS_ACCESS_KEY_ID, B2_ACCOUNT_KEY, AZURE_ACCOUNT_NAME, …); which ones a
	// URL accepts is in destinationCredentialKeys.
	Credentials map[string]string `json:"credentials,omitempty"`
}

type destinationListResp struct {
	Items []destinationView `json:"items"`
}

func (h destinationHandler) list(w http.ResponseWriter, req *http.Request) {
	d, ok := h.target(w, req)
	if !ok {
		return
	}
	secrets, err := d.client.Typed.CoreV1().Secrets(d.id.Namespace).List(req.Context(), metav1.ListOptions{LabelSelector: destinationLabel + "=true"})
	choices, ok := d.selection(w, req)
	if !ok {
		return
	}
	if err != nil {
		writeDestinationError(w, req, err)
		return
	}
	if secrets == nil || secrets.Continue != "" || secrets.RemainingItemCount != nil && *secrets.RemainingItemCount != 0 {
		workloadError(w, req, errScopeChanged)
		return
	}
	out := destinationListResp{Items: make([]destinationView, 0, len(secrets.Items))}
	minimal := []map[string]string{}
	for i := range secrets.Items {
		s := &secrets.Items[i]
		if !d.active(s, s.Name) {
			continue
		}
		if choices == nil {
			out.Items = append(out.Items, d.view(s))
		} else if choices[string(s.UID)] && eligibleRepository(s, d.id.Namespace) {
			minimal = append(minimal, map[string]string{"name": s.Name, "uid": string(s.UID)})
		}
	}
	if choices != nil {
		writeJSON(w, map[string]any{"items": minimal})
		return
	}
	writeJSON(w, out)
}

func (h destinationHandler) get(w http.ResponseWriter, req *http.Request) {
	d, ok := h.target(w, req)
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	s, err := d.client.Typed.CoreV1().Secrets(d.id.Namespace).Get(req.Context(), name, metav1.GetOptions{})
	choices, ok := d.selection(w, req)
	if !ok {
		return
	}
	if err != nil {
		writeDestinationError(w, req, err)
		return
	}
	if !d.active(s, name) || choices != nil && (!choices[string(s.UID)] || !eligibleRepository(s, d.id.Namespace)) {
		httperr.Write(w, req, apierrors.NewNotFound(corev1.Resource("secrets"), name))
		return
	}
	if choices != nil {
		writeJSON(w, map[string]string{"name": s.Name, "uid": string(s.UID)})
		return
	}
	writeJSON(w, d.view(s))
}

func (h destinationHandler) create(w http.ResponseWriter, req *http.Request) {
	d, ok := h.target(w, req)
	if !ok {
		return
	}
	k, ns := d.client, d.id.Namespace
	var in destinationCreate
	if !strictjson.DecodeNonNullBody(w, req, &in, 1<<20) ||
		redactedCredential(in.URL, in.Password, in.SSHPrivateKey, in.KnownHosts) {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	if !dnsLabelRE.MatchString(in.Name) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("name must be a DNS label (lowercase, digits, hyphens)"))
		return
	}
	if serviceCredential(in.Name, "", nil) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("reserved backup destination name"))
		return
	}
	if strings.Contains(in.URL, ":***@") || strings.HasSuffix(in.URL, ":***") || in.URL != "" && strings.TrimSpace(in.URL) == "" {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("supply the complete repository URL"))
		return
	}
	condition, err := destinationConditions(req)
	if err != nil {
		writeCredentialError(w, req, err)
		return
	}
	partial := in.URL == "" || in.Password == ""
	if partial && condition.createOnly {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("url and password are required"))
		return
	}
	if condition.version == "" && !partial {
		actor, ok := d.actor(w, req)
		if !ok {
			return
		}
		if d.can(actor, "destinations:create") {
			if d.createNew(w, req, in, condition.createOnly) {
				return
			}
		} else if condition.createOnly {
			workloadError(w, req, errScopeDenied)
			return
		}
	}
	existing, err := k.Typed.CoreV1().Secrets(ns).Get(req.Context(), in.Name, metav1.GetOptions{})
	actor, ok := d.actor(w, req)
	if !ok {
		return
	}
	if partial && condition.version == "" && apierrors.IsNotFound(err) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("url and password are required"))
		return
	}
	if !d.matches(w, req, condition, existing, err) {
		return
	}
	if !d.active(existing, in.Name) {
		httperr.WriteCode(w, req, http.StatusConflict, errors.New("a different or inactive Secret with that name already exists"))
		return
	}
	can := func(key string) bool { return d.can(actor, key) }
	current := destinationRepo(existing)
	if in.URL != "" && in.URL != current && in.URL == redactRepoURL(current) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("omit the repository URL to retain the current endpoint"))
		return
	}
	d.update(w, req, existing, in, current, can)
}

// A conflict on unconditional create is the only reason to continue to
// the update path. Never retry a create-only request as an upsert.
func (d destinationTarget) createNew(w http.ResponseWriter, req *http.Request, in destinationCreate, createOnly bool) bool {
	ns := d.id.Namespace
	data, err := validatedDestinationData(in)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, err)
		return true
	}
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: in.Name, Namespace: ns, Labels: map[string]string{destinationLabel: "true"}},
		Type:       corev1.SecretTypeOpaque, StringData: data,
	}
	created, err := d.client.Typed.CoreV1().Secrets(ns).Create(req.Context(), desired, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		if !createOnly {
			return false
		}
		writeCredentialError(w, req, errCredentialPrecondition)
		return true
	}
	audit.Attribute(req.Context(), d.id, "destinations:create", in.Name)
	if err != nil {
		writeDestinationError(w, req, err)
		return true
	}
	if _, ok := d.actor(w, req); !ok {
		return true
	}
	if !d.active(created, in.Name) {
		workloadError(w, req, errScopeChanged)
		return true
	}
	writeJSON(w, d.view(created))
	return true
}

func (d destinationTarget) update(w http.ResponseWriter, req *http.Request, existing *corev1.Secret, in destinationCreate, current string, can func(string) bool) {
	k, ns := d.client, d.id.Namespace
	changedRepo := in.URL != "" && in.URL != current
	suppliedProvider := in.SSHPrivateKey != "" || in.KnownHosts != "" || in.Credentials != nil
	if (in.Password != "" || suppliedProvider || in.URL != redactRepoURL(in.URL)) && !can("destinations:replaceCredential") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	fields := map[string]string{}
	if changedRepo {
		hasCredential := hasSecretKey(existing, "password") || hasDestinationCredentials(existing) ||
			hasSecretKey(existing, destinationSSHKeyKey) || hasSecretKey(existing, destinationKnownHostsKey) || current != redactRepoURL(current)
		if !can("destinations:edit") || (hasCredential && in.Password == "") {
			http.Error(w, "changing the repository requires permission to edit it and a replacement credential", http.StatusForbidden)
			return
		}
	}
	if changedRepo || (in.URL != "" && in.Password != "" && !hasSecretKey(existing, "repo")) {
		// A full save of a legacy Secret also supplies the operator's repo key.
		fields["repo"] = in.URL
	}
	if in.Password != "" {
		fields["password"] = in.Password
	}
	drop := map[string]any{}
	// A password-only rotation preserves the connection settings. A full
	// save or a provider change replaces the complete provider key set.
	if changedRepo || (in.URL != "" && in.Password != "") || suppliedProvider {
		if in.URL == "" {
			in.URL = current
		}
		data, err := validatedDestinationData(in)
		if err != nil {
			httperr.WriteCode(w, req, http.StatusBadRequest, err)
			return
		}
		for _, key := range managedDestinationKeys() {
			if value, ok := data[key]; ok {
				fields[key] = value
			} else if hasSecretKey(existing, key) {
				drop[key] = nil
			}
		}
	}
	if len(fields) == 0 && len(drop) == 0 {
		if !can("destinations:edit") && !suppliedProvider {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		writeJSON(w, d.view(existing))
		return
	}
	patch := map[string]any{
		"metadata":   map[string]any{"uid": existing.UID, "resourceVersion": existing.ResourceVersion},
		"stringData": fields,
		"data":       drop,
	}
	patchBytes, _ := json.Marshal(patch)
	action := "destinations:edit"
	if in.Password != "" || suppliedProvider {
		action = "destinations:replaceCredential"
		if changedRepo {
			action = "destinations:edit+replaceCredential"
		}
	}
	audit.Attribute(req.Context(), d.id, action, in.Name)
	updated, err := k.Typed.CoreV1().Secrets(ns).Patch(
		req.Context(), in.Name, types.MergePatchType, patchBytes, metav1.PatchOptions{},
	)
	if err != nil {
		writeDestinationError(w, req, err)
		return
	}
	if _, ok := d.actor(w, req); !ok {
		return
	}
	if !d.active(updated, in.Name) || updated.UID != existing.UID {
		workloadError(w, req, errScopeChanged)
		return
	}
	writeJSON(w, d.view(updated))
}

func (h destinationHandler) del(w http.ResponseWriter, req *http.Request) {
	d, ok := h.target(w, req)
	if !ok {
		return
	}
	condition, err := destinationConditions(req)
	if err != nil {
		writeCredentialError(w, req, err)
		return
	}
	name := chi.URLParam(req, "name")
	secrets := d.client.Typed.CoreV1().Secrets(d.id.Namespace)
	existing, err := secrets.Get(req.Context(), name, metav1.GetOptions{})
	actor, ok := d.actor(w, req)
	if !ok {
		return
	}
	if !d.can(actor, "destinations:delete") {
		workloadError(w, req, errScopeDenied)
		return
	}
	if !d.matches(w, req, condition, existing, err) {
		return
	}
	if !d.active(existing, name) {
		httperr.Write(w, req, apierrors.NewNotFound(corev1.Resource("secrets"), name))
		return
	}
	audit.Attribute(req.Context(), d.id, "destinations:delete", name)
	if err := secrets.Delete(req.Context(), name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion}}); err != nil {
		writeDestinationError(w, req, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validatedDestinationData(in destinationCreate) (map[string]string, error) {
	if err := validateDestinationSSH(&in); err != nil {
		return nil, err
	}
	if err := validateDestinationCredentials(&in); err != nil {
		return nil, err
	}
	return destinationSecretData(&in), nil
}

func destinationRepo(s *corev1.Secret) string {
	// Prefer the operator key "repo"; fall back to the legacy "url" key so
	// destinations written before the key rename still display their URL
	// (re-saving migrates them to "repo").
	url := string(s.Data["repo"])
	if url == "" {
		url = string(s.Data["url"])
	}
	if v, ok := s.StringData["repo"]; ok {
		url = v
	} else if v, ok := s.StringData["url"]; ok {
		url = v
	}
	return url
}

func project(s *corev1.Secret) destinationView {
	repo := destinationRepo(s)
	return destinationView{
		Name:           s.Name,
		URL:            redactRepoURL(repo),
		URLRedacted:    strings.ContainsAny(repo, "?#"),
		HasPassword:    hasSecretKey(s, "password"),
		HasSSHKey:      hasSecretKey(s, destinationSSHKeyKey) && hasSecretKey(s, destinationKnownHostsKey),
		HasCredentials: hasDestinationCredentials(s),
		CreatedAt:      s.CreationTimestamp.Format("2006-01-02T15:04:05Z"),
	}
}

// redactRepoURL hides the password in a restic repository URL's userinfo
// (rest:https://user:pass@host/repo), so destinations:read holders never see it.
// Query strings and fragments can also carry credentials.
func redactRepoURL(repo string) string {
	visible, _, _ := strings.Cut(repo, "?")
	visible, _, _ = strings.Cut(visible, "#")
	start := strings.Index(visible, "://")
	if start >= 0 {
		start += len("://")
	} else if i := strings.IndexByte(visible, ':'); i >= 0 {
		// Restic also accepts the scp-like sftp:user@host:/repo form.
		start = i + 1
	} else {
		return visible
	}
	rest := visible[start:]
	colon := strings.IndexByte(rest, ':')
	if colon < 0 || strings.Contains(rest[:colon], "/") {
		return visible
	}
	at := strings.LastIndexByte(rest, '@')
	laterAt := strings.Contains(repo[len(visible):], "@")
	if at > colon && !laterAt {
		return visible[:start+colon] + ":***" + rest[at:]
	}
	// A malformed password can itself contain an unescaped '@', '/',
	// '?' or '#'. If the last @ lies after a query or fragment marker
	// we cannot distinguish the apparent host and path from a password.
	if laterAt {
		return visible[:start+colon] + ":***"
	}
	return visible
}

// Do not let a second label repurpose a credential belonging to a server
// or to panel infrastructure. External Secret controllers can still own
// independent backup destinations.
func isDestination(s *corev1.Secret) bool {
	if s == nil || s.Labels[destinationLabel] != "true" || sa.HasRCONGrant(s.Annotations) {
		return false
	}
	for _, owner := range s.OwnerReferences {
		if owner.Kind == "GameServer" {
			return false
		}
	}
	labels := maps.Clone(s.Labels)
	delete(labels, destinationLabel)
	delete(labels, "gameplane.local/managed-by")
	return !serviceCredential(s.Name, string(s.Type), labels)
}
