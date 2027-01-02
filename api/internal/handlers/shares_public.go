package handlers

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// MountPublicShares wires unauthenticated share link resolution and start.
// Must be mounted at the root level with only the share rate limiter.
func MountPublicShares(r chi.Router, rt *access.Runtime, shareLimiter *auth.TokenBucket) {
	r.Route("/shares/{token}", func(r chi.Router) {
		public := r.With(publicSharePrivacy, shareLimiter.Middleware)
		public.Get("/", resolveShareHandler(rt))
		public.Post("/start", startShareHandler(rt))
	})
}

// chi has already captured the token in its route context. Mask the path
// before even the rate limiter, whose error writer logs the request URL.
func publicSharePrivacy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		masked := r.Clone(r.Context())
		masked.URL.Path = "/shares/<token>"
		if r.Method == http.MethodPost {
			masked.URL.Path += "/start"
		}
		masked.URL.RawPath, masked.URL.RawQuery = "", ""
		masked.RequestURI = masked.URL.Path
		next.ServeHTTP(w, masked)
	})
}

type sharePublicResp struct {
	ServerName      string     `json:"serverName"`
	InstanceName    string     `json:"instanceName"`
	Description     string     `json:"description,omitempty"`
	Status          string     `json:"status"`
	ManuallyStopped bool       `json:"manuallyStopped"`
	CanStart        bool       `json:"canStart"`
	Address         *shareAddr `json:"address,omitempty"`
	PlayersOnline   *int32     `json:"playersOnline,omitempty"`
}

type shareAddr struct {
	Host string `json:"host"`
	Port int32  `json:"port"`
}

// resolveShareHandler looks up a share link by token and returns a minimal
// public view of the server (no namespace, cluster, owner, version, etc.).
// Token is a path segment; audit redaction masks it in the recorded path.
// All failures return 404 with identical body so probing reveals nothing.
func resolveShareHandler(rt *access.Runtime) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		share, ok := resolvePublicShare(w, req, rt)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(share.view)
		_ = rt.Store.TouchShareLink(req.Context(), share.link.ID)
	}
}

func (s *publicShare) project(can func(string, string) bool, balancer *corev1.Service) {
	obj := s.server
	s.view.ServerName = s.link.ServerName
	s.view.Status = getPhase(obj)
	if can("settings.general.view", "description") {
		s.view.Description = strings.TrimSpace(obj.GetAnnotations()["gameplane.local/description"])
	}
	if can("players.count", "") {
		gateStaleAgent(obj)
		s.view.PlayersOnline = getPlayersOnline(obj)
	}
	// Apply Blocks to the fields contributing to each candidate. A hidden
	// relay must not suppress an independently published native address.
	readable := func(fields ...string) bool {
		for _, field := range fields {
			if !can("settings.networking.view", field) {
				return false
			}
		}
		return true
	}
	s.view.Address = getPublicAddress(obj, readable, balancer)
}

// startShareHandler wakes a sleeping server if the share link has canStart=true.
// Token is a path segment; audit redaction masks it in the recorded path.
// If canStart is false, returns 404 (not 403).
func startShareHandler(rt *access.Runtime) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		share, ok := resolvePublicShare(w, req, rt)
		if !ok {
			return
		}
		link, k, obj := share.link, share.client, share.server
		// Share links only request an idle wake. A manual stop is the owner's
		// power policy and must not be accepted as a start that cannot succeed.
		if share.view.ManuallyStopped {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "server stopped"})
			return
		}

		// Bind the wake to the object checked above, including legacy links.
		// Never retry against a server recreated under the same name.
		wakeToken := strconv.FormatInt(time.Now().UTC().UnixNano(), 10)
		patch, _ := json.Marshal(conditionObjectPatch(map[string]any{
			"metadata": map[string]any{
				"annotations": map[string]any{idleWakeRequestedAnnotation: wakeToken},
			},
		}, obj))
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).
			Namespace(link.Namespace).
			Patch(req.Context(), link.ServerName, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			if apierrors.IsConflict(err) || apierrors.IsInvalid(err) || apierrors.IsNotFound(err) {
				hidePublicShare(w)
				return
			}
			httperr.Write(w, req, err)
			return
		}

		w.WriteHeader(http.StatusAccepted)
		_ = rt.Store.TouchShareLink(req.Context(), link.ID)
	}
}

// serverReplacedSinceLink reports whether obj is not the GameServer the link
// was minted for, i.e. that server was deleted and a new one now holds the
// same name. A link carrying a ServerUID is valid only while the live
// server's UID equals it; the UID is authoritative and the timestamp is not
// consulted (creationTimestamp has 1s precision, so a same-second
// delete+recreate would pass a timestamp comparison). A legacy link
// (ServerUID == "", minted before migration 013) falls back to the
// creationTimestamp check. Only an earlier creation second establishes a
// match. Missing or same-second timestamps cannot rule out replacement.
func serverReplacedSinceLink(obj *unstructured.Unstructured, link db.ShareLink) bool {
	if link.ServerUID != "" {
		return string(obj.GetUID()) != link.ServerUID
	}
	created := obj.GetCreationTimestamp().Time
	return created.IsZero() || !created.Before(link.CreatedAt.Truncate(time.Second))
}

// getPhase extracts the server's phase (status.phase).
func getPhase(obj *unstructured.Unstructured) string {
	phase, ok, err := unstructured.NestedString(obj.Object, "status", "phase")
	if err != nil || !ok {
		return "Unknown"
	}
	return phase
}

// getPlayersOnline extracts player count from status.agent.playersOnline if present.
func getPlayersOnline(obj *unstructured.Unstructured) *int32 {
	val, ok, err := unstructured.NestedFieldNoCopy(obj.Object, "status", "agent", "playersOnline")
	if err != nil || !ok {
		return nil
	}
	// NestedFieldNoCopy returns interface{}, could be float64 (JSON number) or int64.
	switch v := val.(type) {
	case float64:
		if v < 0 || v > 2147483647 {
			return nil
		}
		n := int32(v)
		return &n
	case int64:
		if v < 0 || v > 2147483647 {
			return nil
		}
		n := int32(v)
		return &n
	case int:
		if v < 0 || v > 2147483647 {
			return nil
		}
		n := int32(v)
		return &n
	}
	return nil
}

// getPublicAddress picks a published host and its matching port. The operator
// resolves per-server and template hostnames after the backing Service is ready.
func getPublicAddress(obj *unstructured.Unstructured, readable func(...string) bool, balancer *corev1.Service) *shareAddr {
	endpoints, ok, err := unstructured.NestedSlice(obj.Object, "status", "endpoints")
	if err != nil || !ok || len(endpoints) == 0 {
		return nil
	}

	expose, _, _ := unstructured.NestedString(obj.Object, "spec", "networking", "expose")
	configuredHost, _, _ := unstructured.NestedString(obj.Object, "spec", "networking", "hostname")
	var best *shareAddr
	bestRank := 0
	for _, ep := range endpoints {
		epMap, ok := ep.(map[string]interface{})
		if !ok {
			continue
		}
		private, _, err := unstructured.NestedBool(epMap, "private")
		if err != nil || private {
			continue
		}
		host, _, _ := unstructured.NestedString(epMap, "host")
		port := nestedPort(epMap)
		if host == "" || host == "None" || port == 0 {
			continue
		}
		provider, _, err := unstructured.NestedString(epMap, "tunnelProvider")
		if err != nil {
			continue
		}
		serviceAddress, _, _ := unstructured.NestedString(epMap, "serviceAddress")
		switch provider {
		case "":
			if !readable("hostname", "expose", "address", "portOverrides", "dns.publish", "dns.publicMappings") {
				continue
			}
			// ClusterIP is the default. Its endpoints carry a Service IP
			// even though they are unreachable outside the cluster.
			switch expose {
			case "LoadBalancer":
				if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && !shareIngressMatches(balancer, addr, port, epMap) {
					continue
				}
			case "NodePort", "Hostport":
				if serviceAddress == "" || serviceAddress == host {
					continue
				}
			default:
				continue
			}
		case "frp":
			if !readable("tunnel.enabled", "tunnel.provider", "tunnel.frp.serverAddr", "tunnel.frp.remotePorts") {
				continue
			}
		case "playit":
			if !readable("tunnel.enabled", "tunnel.provider", "tunnel.playit.tunnelName") {
				continue
			}
		default:
			// Tailscale is always private, even on stale status missing
			// the private flag. New providers need explicit review.
			continue
		}

		rank := shareAddressRank(host, configuredHost, serviceAddress, provider)
		if rank > bestRank {
			best = &shareAddr{Host: host, Port: port}
			bestRank = rank
		}
	}
	return best
}

func shareAddressRank(host, configuredHost, serviceAddress, provider string) int {
	const (
		invalid = iota
		nativeIP
		tunnelIP
		nativeDNS
		tunnelDNS
		advertisedDNS
	)
	// Some providers wrap IPv6 literals in brackets for use with a port.
	if strings.HasPrefix(host, "[") {
		addr, err := netip.ParseAddrPort(host + ":0")
		if err != nil {
			return invalid
		}
		host = addr.Addr().String()
	}
	if _, err := netip.ParseAddr(host); err == nil {
		if provider != "" {
			return tunnelIP
		}
		return nativeIP
	}
	if len(validation.IsDNS1123Subdomain(strings.ToLower(strings.TrimSuffix(host, ".")))) != 0 {
		return invalid
	}
	if provider != "" {
		return tunnelDNS
	}
	// The operator may advertise a template default identical to the load
	// balancer's ingress hostname. Its source is indistinguishable in status.
	if strings.EqualFold(host, configuredHost) || (configuredHost == "" && serviceAddress != "") {
		return advertisedDNS
	}
	return nativeDNS
}

// nestedPort extracts the "port" field from an endpoint map as an int32.
// unstructured.NestedInt64 only accepts a value already typed as int64, but
// endpoint maps are not guaranteed to come from that exact path: objects
// decoded from raw JSON (encoding/json into map[string]interface{}) yield
// float64 for every number, and objects built directly in Go (e.g. test
// fixtures) may use a plain int. Handle all three so callers get a port
// regardless of how the unstructured object was constructed. Valid ports are
// 0-65535; invalid values return 0.
func nestedPort(epMap map[string]interface{}) int32 {
	switch v := epMap["port"].(type) {
	case int64:
		if v < 0 || v > 65535 {
			return 0
		}
		return int32(v)
	case float64:
		if v < 0 || v > 65535 {
			return 0
		}
		return int32(v)
	case int32:
		if v < 0 || v > 65535 {
			return 0
		}
		return v
	case int:
		if v < 0 || v > 65535 {
			return 0
		}
		return int32(v)
	}
	return 0
}
