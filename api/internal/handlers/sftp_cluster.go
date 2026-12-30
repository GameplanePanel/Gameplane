package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// SFTPClusterMount wires the per-cluster SFTP endpoint routes (spec 040, US4). A nil Sessions skips them.
type SFTPClusterMount struct {
	Sessions *auth.SessionStore
	// Kube reads the host key Secret and checks that a cluster registration exists. It may be nil.
	Kube *kube.Client
	// Record returns the presence record of the SFTP add-on, and false while it is not installed (spec 058).
	// When it is set, the fields below it are ignored and follow the record instead.
	Record func() (addon.SFTPRecord, bool)
	// PublicAddress is the panel's own endpoint address (host or host:port).
	PublicAddress string
	// HostKeySecret names the Secret (key host_key) in Namespace that holds the panel's SFTP host key.
	HostKeySecret string
	// Namespace is the release namespace: the host key Secret is rendered there, and the API's Role grants
	// get on it there (charts/gameplane-sftp/templates/sftp.yaml).
	Namespace string
	// Enabled reports whether the panel's own SFTP endpoint is deployed.
	Enabled bool
	// Port is the SFTP port the endpoint listens on. PublicAddress may carry its own port instead.
	Port int
	// NodePortService names the Service in Namespace whose node port users reach, when Kubernetes picked that
	// port. It then replaces Port.
	NodePortService string
}

// current returns m with the endpoint fields taken from the add-on's record, when m follows one. An endpoint
// that logs in to another panel is not this panel's own, so it counts as not deployed here.
func (m SFTPClusterMount) current() SFTPClusterMount {
	if m.Record == nil {
		return m
	}
	rec, installed := m.Record()
	if !installed || !rec.Local {
		rec = addon.SFTPRecord{}
	}
	m.Enabled = rec.Local
	m.PublicAddress = rec.PublicAddress
	m.HostKeySecret = rec.HostKeySecret
	m.Port = rec.Port
	m.NodePortService = rec.NodePortService
	return m
}

// sftpClusterDeps is what the SFTP cluster routes need. Functions keep the handlers testable without a cluster.
type sftpClusterDeps struct {
	sessions       *auth.SessionStore
	defaultCluster string
	localAddress   string
	// currentAddress replaces localAddress when the address can change while the API runs.
	currentAddress func() string
	// exists reports whether cluster is a known cluster (the panel's own or a registered remote).
	exists func(ctx context.Context, cluster string) (bool, error)
	// localFingerprint returns the panel's SFTP host key fingerprint, or "" when no key is stored yet.
	localFingerprint func(ctx context.Context) (string, error)
}

type sftpClusterCapabilities struct {
	ViewEndpoint bool `json:"viewEndpoint"`
	EditEndpoint bool `json:"editEndpoint"`
	ViewTokens   bool `json:"viewTokens"`
	IssueToken   bool `json:"issueToken"`
	RevokeToken  bool `json:"revokeToken"`
}

type sftpRegistrationView struct {
	RegistrationVersion string                  `json:"registrationVersion,omitempty"`
	Cluster             string                  `json:"cluster"`
	Local               bool                    `json:"local"`
	Tokens              []auth.SFTPServiceToken `json:"tokens,omitzero"`
	Capabilities        sftpClusterCapabilities `json:"capabilities"`
}

// sftpClusterView includes the nullable endpoint fields for endpoint readers.
type sftpClusterView struct {
	sftpRegistrationView
	EndpointVersion    string  `json:"endpointVersion,omitempty"`
	Address            *string `json:"address"`
	HostKeyFingerprint *string `json:"hostKeyFingerprint"`
}

// sftpTokenCreated is a new service token. Token is the only time the secret is returned.
type sftpTokenCreated struct {
	auth.SFTPServiceToken
	Token string `json:"token"`
}

type sftpEndpointReq struct {
	Address            string `json:"address"`
	HostKeyFingerprint string `json:"hostKeyFingerprint"`
}

type sftpClusterHandler struct {
	d sftpClusterDeps
}

// mountSFTPClusterRoutes registers the SFTP routes under /clusters (called from MountClustersWithSFTP,
// because chi panics when /clusters is routed twice). Each service duty is checked on its registration.
func mountSFTPClusterRoutes(r chi.Router, d sftpClusterDeps) {
	h := &sftpClusterHandler{d: d}
	r.Get("/{name}/sftp", h.get)
	r.Put("/{name}/sftp", h.putEndpoint)
	r.Post("/{name}/sftp-token", h.createToken)
	r.Delete("/{name}/sftp-token/{id}", h.revokeToken)
}

const (
	sftpRegistrationHeader = "X-Gameplane-Registration-Version"
	sftpEndpointHeader     = "X-Gameplane-Endpoint-Version"
)

// cluster refuses token callers, checks the caller and the cluster name, and writes the error itself.
func (h *sftpClusterHandler) cluster(w http.ResponseWriter, req *http.Request, duties ...string) (string, bool) {
	if refuseTokenCaller(w, req) {
		return "", false
	}
	if _, ok := callerID(w, req); !ok {
		return "", false
	}
	name := chi.URLParam(req, "name")
	for _, key := range duties {
		if !rbac.SFTPRequestDuty(req.Context(), name, key) {
			return "", accountDenied(w, req)
		}
	}
	if len(duties) == 0 && !rbac.SFTPRequestDuty(req.Context(), name, "sftp:endpoint:read") && !rbac.SFTPRequestDuty(req.Context(), name, "sftp:tokens:read") {
		return "", accountDenied(w, req)
	}
	known, err := h.d.exists(req.Context(), name)
	if err != nil {
		httperr.Write(w, req, err)
		return "", false
	}
	if !known {
		httperr.WriteMessage(w, req, messages.New(httperr.IDNotFound, nil))
		return "", false
	}
	if req.Method != http.MethodGet {
		version := req.Header.Values(sftpRegistrationHeader)
		if len(version) != 0 && (len(version) != 1 || version[0] == "" || version[0] != auth.SFTPRegistrationVersion(req.Context(), name)) {
			http.Error(w, "SFTP registration changed", http.StatusConflict)
			return "", false
		}
		endpoint := req.Header.Values(sftpEndpointHeader)
		if len(endpoint) != 0 && (req.Method != http.MethodPut || len(endpoint) != 1 || endpoint[0] == "") {
			http.Error(w, "invalid SFTP endpoint version", http.StatusConflict)
			return "", false
		}
	}
	return name, true
}

// endpoint returns the address and fingerprint of cluster: the add-on record and the host key Secret for the
// panel's own cluster, the stored registration for a remote one.
func (h *sftpClusterHandler) endpoint(ctx context.Context, cluster string) (string, string, error) {
	if cluster == h.d.defaultCluster {
		fp, err := h.d.localFingerprint(ctx)
		if err != nil {
			return "", "", err
		}
		address := h.d.localAddress
		if h.d.currentAddress != nil {
			address = h.d.currentAddress()
		}
		if !validSFTPAddress(address) {
			return "", fp, nil
		}
		return address, fp, nil
	}
	ep, found, err := h.d.sessions.GetSFTPClusterEndpoint(ctx, cluster)
	if err != nil || !found {
		return "", "", err
	}
	return ep.Address, ep.HostKeyFingerprint, nil
}

// get returns the endpoint and the active service tokens of a cluster. Secrets never appear.
func (h *sftpClusterHandler) get(w http.ResponseWriter, req *http.Request) {
	name, ok := h.cluster(w, req)
	if !ok {
		return
	}
	ctx := req.Context()
	view := sftpClusterView{sftpRegistrationView: sftpRegistrationView{Cluster: name, Local: name == h.d.defaultCluster}}
	view.RegistrationVersion = auth.SFTPRegistrationVersion(ctx, name)
	w.Header().Set("Cache-Control", "no-store")
	rights := &view.Capabilities
	if rbac.SFTPRequestDuty(ctx, name, "sftp:endpoint:read") {
		address, fp, err := h.endpoint(ctx, name)
		if errors.Is(err, sql.ErrNoRows) {
			httperr.WriteMessage(w, req, messages.New(httperr.IDNotFound, nil))
			return
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		view.EndpointVersion = auth.SFTPEndpointVersion(view.RegistrationVersion, address, fp)
		if address != "" {
			view.Address = &address
		}
		if fp != "" {
			view.HostKeyFingerprint = &fp
		}
	}
	if rbac.SFTPRequestDuty(ctx, name, "sftp:tokens:read") {
		view.Tokens = []auth.SFTPServiceToken{}
		tokens, err := h.d.sessions.ListSFTPServiceTokens(ctx, name)
		if errors.Is(err, sql.ErrNoRows) {
			httperr.WriteMessage(w, req, messages.New(httperr.IDNotFound, nil))
			return
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		for _, t := range tokens {
			if t.RevokedAt == nil {
				view.Tokens = append(view.Tokens, t)
			}
		}
	}
	allowed, err := rbac.CurrentSFTPDuties(ctx, name)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	rights.ViewEndpoint = allowed("sftp:endpoint:read")
	rights.ViewTokens = allowed("sftp:tokens:read")
	rights.EditEndpoint = rights.ViewEndpoint && !view.Local && allowed("sftp:endpoint:edit")
	rights.IssueToken = rights.ViewTokens && allowed("sftp:tokens:issue")
	rights.RevokeToken = rights.ViewTokens && allowed("sftp:tokens:revoke")
	if !rights.ViewTokens {
		view.Tokens = nil
		if !rights.ViewEndpoint {
			httperr.WriteMessage(w, req, messages.New(httperr.IDNotFound, nil))
			return
		}
	}
	if !rights.ViewEndpoint {
		writeJSON(w, view.sftpRegistrationView)
		return
	}
	writeJSON(w, view)
}

// putEndpoint stores the address and host key fingerprint of a remote cluster's SFTP endpoint.
func (h *sftpClusterHandler) putEndpoint(w http.ResponseWriter, req *http.Request) {
	name, ok := h.cluster(w, req, "sftp:endpoint:read", "sftp:endpoint:edit")
	if !ok {
		return
	}
	if name == h.d.defaultCluster {
		httperr.WriteMessage(w, req, messages.New("server.sftp.endpoint_local", nil))
		return
	}
	var body sftpEndpointReq
	if !strictJSONBody(w, req, &body, 1<<20) {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return
	}
	address := strings.TrimSpace(body.Address)
	if !validSFTPAddress(address) {
		httperr.WriteMessage(w, req, messages.New("server.sftp.endpoint_invalid", nil))
		return
	}
	fp := strings.TrimSpace(body.HostKeyFingerprint)
	if !validSFTPHostKeyFingerprint(fp) {
		httperr.WriteMessage(w, req, messages.New("server.sftp.fingerprint_invalid", nil))
		return
	}
	ep, err := h.d.sessions.SetSFTPClusterEndpointIfCurrent(req.Context(), auth.SFTPClusterEndpoint{
		Cluster: name, Address: address, HostKeyFingerprint: fp,
	}, req.Header.Get(sftpEndpointHeader))
	if sftpRegistrationWriteFailed(w, req, err) {
		return
	}
	writeJSON(w, ep)
}

func sftpRegistrationWriteFailed(w http.ResponseWriter, req *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, auth.ErrSFTPEndpointChanged):
		http.Error(w, "SFTP endpoint changed", http.StatusConflict)
	case errors.Is(err, auth.ErrCredentialSessionChanged):
		accountDenied(w, req)
	case errors.Is(err, sql.ErrNoRows), apierrors.IsNotFound(err):
		httperr.WriteMessage(w, req, messages.New(httperr.IDNotFound, nil))
	default:
		httperr.Write(w, req, err)
	}
	return true
}

// The dashboard sends no token body. Clients using an empty JSON object
// can do so, but a null or an additional field cannot choose a target.
func validSFTPTokenBody(w http.ResponseWriter, req *http.Request) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 1<<20))
	var empty *struct{}
	if err != nil || len(bytes.Trim(raw, " \t\r\n")) != 0 && (!strictjson.Decode(raw, &empty) || empty == nil) {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return false
	}
	return true
}

// createToken mints a service token for a cluster. The token is returned once. Two active tokens per cluster
// at most, so rotation is create, roll the endpoint, then revoke the old one.
func (h *sftpClusterHandler) createToken(w http.ResponseWriter, req *http.Request) {
	name, ok := h.cluster(w, req, "sftp:tokens:read", "sftp:tokens:issue")
	if !ok || !validSFTPTokenBody(w, req) {
		return
	}
	tok, raw, err := h.d.sessions.CreateSFTPServiceToken(req.Context(), name)
	if errors.Is(err, auth.ErrSFTPServiceTokenLimit) {
		httperr.WriteMessage(w, req, messages.New("server.sftp.token_limit_reached", nil))
		return
	}
	if sftpRegistrationWriteFailed(w, req, err) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSONCreated(w, sftpTokenCreated{SFTPServiceToken: tok, Token: raw})
}

// revokeToken revokes one active service token of a cluster. Tokens of other clusters are not found.
func (h *sftpClusterHandler) revokeToken(w http.ResponseWriter, req *http.Request) {
	name, ok := h.cluster(w, req, "sftp:tokens:read", "sftp:tokens:revoke")
	if !ok || !validSFTPTokenBody(w, req) {
		return
	}
	id, ok := parseIDParam(w, req, "id")
	if !ok {
		return
	}
	err := h.d.sessions.RevokeSFTPServiceToken(req.Context(), name, id)
	if errors.Is(err, auth.ErrSFTPNotFound) {
		httperr.WriteMessage(w, req, messages.New("server.sftp.token_not_found", nil))
		return
	}
	if sftpRegistrationWriteFailed(w, req, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
