package handlers

import (
	"bytes"
	"context"
	"crypto"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"
	"golang.org/x/net/idna"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
	// PublicAddress is sftp.publicAddress from the chart: the panel's own endpoint address (host or host:port).
	PublicAddress string
	// HostKeySecret names the Secret (key host_key) in Namespace that holds the panel's SFTP host key.
	HostKeySecret string
	// Namespace is the release namespace: the host key Secret is rendered there, and the API's Role grants
	// get on it there (charts/gameplane/templates/api.yaml).
	Namespace string
	// Enabled reports whether the panel's own SFTP endpoint is deployed (sftp.enabled).
	Enabled bool
	// Port is the SFTP port the endpoint listens on (sftp.port). PublicAddress may carry its own port instead.
	Port int
}

// sftpClusterDeps is what the SFTP cluster routes need. Functions keep the handlers testable without a cluster.
type sftpClusterDeps struct {
	sessions       *auth.SessionStore
	defaultCluster string
	localAddress   string
	// exists reports whether cluster is a known cluster (the panel's own or a registered remote).
	exists func(ctx context.Context, cluster string) (bool, error)
	// localFingerprint returns the panel's SFTP host key fingerprint, or "" when no key is stored yet.
	localFingerprint func(ctx context.Context) (string, error)
}

// sftpHostKeyDataKey is the Secret key the chart writes the SFTP host key under.
const sftpHostKeyDataKey = "host_key"

func validSFTPHostKeyFingerprint(fp string) bool {
	body, ok := strings.CutPrefix(fp, "SHA256:")
	if !ok || len(body) != base64.RawStdEncoding.EncodedLen(sha256.Size) {
		return false
	}
	digest, err := base64.RawStdEncoding.Strict().DecodeString(body)
	return err == nil && len(digest) == sha256.Size
}

// sftpHostKeyFingerprint returns the OpenSSH SHA256 fingerprint of the public half of a PEM private host key.
func sftpHostKeyFingerprint(pemData []byte) (string, error) {
	raw, err := ssh.ParseRawPrivateKey(pemData)
	if err != nil {
		return "", fmt.Errorf("parse sftp host key: %w", err)
	}
	signer, ok := raw.(crypto.Signer)
	if !ok {
		return "", errors.New("sftp host key has no public half")
	}
	pub, err := ssh.NewPublicKey(signer.Public())
	if err != nil {
		return "", fmt.Errorf("sftp host key public half: %w", err)
	}
	return ssh.FingerprintSHA256(pub), nil
}

// localSFTPFingerprint reads the panel's host key Secret and fingerprints it. A missing Secret, a Secret the
// API may not read (a Forbidden answer means the release Role is missing its resourceNames rule) or an
// unreadable key is logged and reported as "" so the cluster view still loads.
func localSFTPFingerprint(k *kube.Client, ns, secretName string) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		secrets := k.Secrets(ns)
		if secrets == nil {
			return "", nil
		}
		secret, err := secrets.Get(ctx, secretName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return "", nil
		}
		if apierrors.IsForbidden(err) {
			slog.Warn("sftp: no read access to host key secret, fingerprint not shown", "secret", secretName, "namespace", ns, "err", err)
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("read sftp host key secret: %w", err)
		}
		if secret == nil || secret.GetName() != secretName || secret.GetNamespace() != ns || secret.DeletionTimestamp != nil {
			return "", nil
		}
		data := secret.Data[sftpHostKeyDataKey]
		if len(data) == 0 {
			return "", nil
		}
		fp, err := sftpHostKeyFingerprint(data)
		if err != nil {
			slog.Warn("sftp: host key secret unreadable, fingerprint not shown", "secret", secretName, "err", err)
			return "", nil
		}
		return fp, nil
	}
}

// clusterExists reports whether name is the panel's own cluster or a Cluster registration.
func clusterExists(defaultID string, k *kube.Client) func(ctx context.Context, name string) (bool, error) {
	return func(ctx context.Context, name string) (bool, error) {
		if name == defaultID {
			return true, nil
		}
		registrations := k.Clusters()
		if registrations == nil {
			return false, nil
		}
		registration, err := registrations.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("get cluster %s: %w", name, err)
		}
		return registration != nil && registration.GetName() == name && registration.GetNamespace() == "" &&
			registration.GetUID() != "" && registration.GetDeletionTimestamp() == nil, nil
	}
}

// validSFTPAddress accepts host, host:port, [v6]:port. The address is shown to users, so it carries no path,
// userinfo or scheme.
func validSFTPAddress(addr string) bool {
	if addr == "" || len(addr) > 255 || strings.ContainsAny(addr, "/\\@?#") ||
		strings.ContainsFunc(addr, func(r rune) bool { return unicode.IsSpace(r) || unicode.In(r, unicode.Cc, unicode.Cf) }) {
		return false
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
			host = addr[1 : len(addr)-1]
		} else if strings.ContainsAny(addr, ":[]") {
			return false
		} else {
			host = addr
		}
	} else {
		n, convErr := strconv.ParseUint(port, 10, 16)
		if convErr != nil || n == 0 {
			return false
		}
	}
	if strings.HasPrefix(addr, "[") {
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.Is6() && ip.Zone() == ""
	}
	// Validate international hostnames without rewriting the display
	// spelling. Permit an absolute name's single trailing root dot.
	ascii, err := idna.Lookup.ToASCII(host)
	name := strings.TrimSuffix(ascii, ".")
	if err != nil || !dnsName(name) {
		return false
	}
	if strings.Trim(name, "0123456789.") == "" {
		// Numeric literals must not be interpreted as shortened, octal
		// or out-of-range addresses by different SSH clients.
		ip, err := netip.ParseAddr(strings.TrimSuffix(host, "."))
		return err == nil && ip.Is4()
	}
	return true
}

// splitSFTPAddress splits a validated host, host:port or [v6]:port address. Without a port, defaultPort applies.
func splitSFTPAddress(addr string, defaultPort int) (string, int) {
	if host, port, err := net.SplitHostPort(addr); err == nil {
		if n, convErr := strconv.Atoi(port); convErr == nil {
			return host, n
		}
	}
	return strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]"), defaultPort
}

// LocalSFTPEndpointSource is the endpoint source for GET /users/me/sftp (spec 040). It reports the panel's own
// cluster only while the SFTP endpoint is deployed and its public address is configured; otherwise it reports
// no endpoint, which the personal page shows as null.
func LocalSFTPEndpointSource(m SFTPClusterMount, defaultCluster string) SFTPEndpointSource {
	fingerprint := localSFTPFingerprint(m.Kube, m.Namespace, m.HostKeySecret)
	return func(ctx context.Context, cluster string) (SFTPEndpoint, bool) {
		if !m.Enabled || cluster != defaultCluster || m.PublicAddress == "" {
			return SFTPEndpoint{}, false
		}
		if !validSFTPAddress(m.PublicAddress) {
			slog.Warn("sftp: invalid publicAddress, endpoint not shown")
			return SFTPEndpoint{}, false
		}
		host, port := splitSFTPAddress(m.PublicAddress, m.Port)
		if port < 1 || port > 65535 {
			return SFTPEndpoint{}, false
		}
		fp, err := fingerprint(ctx)
		if err != nil {
			slog.Warn("sftp: host key fingerprint unavailable, endpoint shown without it", "err", err)
			fp = ""
		}
		return SFTPEndpoint{Address: host, Port: port, HostKeyFingerprint: fp}, true
	}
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

// endpoint returns the address and fingerprint of cluster: chart values and the host key Secret for the
// panel's own cluster, the stored registration for a remote one.
func (h *sftpClusterHandler) endpoint(ctx context.Context, cluster string) (string, string, error) {
	if cluster == h.d.defaultCluster {
		fp, err := h.d.localFingerprint(ctx)
		if err != nil {
			return "", "", err
		}
		if !validSFTPAddress(h.d.localAddress) {
			return "", fp, nil
		}
		return h.d.localAddress, fp, nil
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
