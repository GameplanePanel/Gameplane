package ws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// AgentClient makes one-shot JSON GETs against agent sidecars over the same
// mTLS material the proxy uses. Handlers use it when they need agent data
// server-side (e.g. the mod update check reads the installed-mod manifest)
// instead of proxying a browser request through.
type AgentClient struct {
	transport agentTransport
	gateway   *agentGatewayResolver
}

// NewAgentClient builds a client from the agent mTLS flags. It fails when
// the material is missing/invalid — callers treat that like the proxy does
// (degrade to 503, don't crash startup).
func NewAgentClient(caBundle, clientCert, clientKey string) (*AgentClient, error) {
	tlsCfg, err := agentTLSConfig(caBundle, clientCert, clientKey)
	if err != nil {
		return nil, err
	}
	return &AgentClient{
		transport: newDirectAgentTransport(tlsCfg, 15*time.Second),
	}, nil
}

// NewClusterAgentClient supports local agents and configured remote gateways.
// Missing local mTLS does not disable remote clusters with their own credentials.
func NewClusterAgentClient(reg *kube.Registry, namespace, caBundle, clientCert, clientKey string) *AgentClient {
	client := &AgentClient{gateway: &agentGatewayResolver{registry: reg, namespace: namespace}}
	if tlsCfg, err := agentTLSConfig(caBundle, clientCert, clientKey); err == nil {
		client.transport = newDirectAgentTransport(tlsCfg, 15*time.Second)
	}
	return client
}

// ConfiguredForCluster preserves the local missing-mTLS response while allowing
// remote-only central deployments to use gateway credentials.
func (c *AgentClient) ConfiguredForCluster(cluster string) bool {
	if cluster == "" || cluster == scope.DefaultCluster {
		return c.transport != nil
	}
	return c.gateway != nil && c.gateway.registry != nil
}

// agentRespCap bounds one-shot agent responses. These are small JSON
// payloads (mod listings), nothing like the file proxy's traffic.
const agentRespCap = 8 << 20 // 8 MiB

// GetJSON fetches an agent endpoint and decodes its JSON body into out.
func (c *AgentClient) GetJSON(ctx context.Context, name, namespace, path string, out any) error {
	return c.GetJSONForCluster(ctx, scope.DefaultCluster, name, namespace, path, out)
}

// GetJSONForCluster resolves the same registered cluster as its caller's resource
// lookup. The remote transport binds the operation to the live server UID.
func (c *AgentClient) GetJSONForCluster(ctx context.Context, cluster, name, namespace, path string, out any) error {
	if _, bound := access.ServerFrom(ctx); bound && path != gatewayprotocol.ScopedMods {
		return errors.New("invalid scoped manifest route")
	}
	resp, cancel, err := c.get(ctx, cluster, agentTarget{name: name, namespace: namespace}, path, "", "application/json")
	if err != nil {
		return err
	}
	defer cancel()
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("agent GET %s: status %d", path, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, agentRespCap+1))
	if err != nil || len(raw) > agentRespCap || !strictjson.UniqueFields(json.NewDecoder(bytes.NewReader(raw))) {
		return errors.New("invalid agent response")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("agent GET %s: decode: %w", path, err)
	}
	return nil
}

// ErrAgentFileNotFound is returned by ReadFileForCluster when the agent
// answers 404 for the requested path.
var ErrAgentFileNotFound = errors.New("agent file not found")

// ReadFileForCluster reads one small file below the server's data mount
// through the agent's /files/read. At most limit bytes are returned (a longer
// file is cut, not an error). A missing file is ErrAgentFileNotFound; any other
// failure (no pod, agent unreachable, 4xx/5xx) is a wrapped error.
func (c *AgentClient) ReadFileForCluster(ctx context.Context, cluster, name, namespace, path string, limit int64) ([]byte, error) {
	return c.readFile(ctx, cluster, agentTarget{name: name, namespace: namespace}, path, limit)
}

// ReadFileForUID binds a background adoption read to the exact object that
// supplied the legacy configuration, even without a browser grant.
func (c *AgentClient) ReadFileForUID(ctx context.Context, cluster, name, namespace, uid, path string, limit int64) ([]byte, error) {
	if uid == "" {
		return nil, rbac.ErrServerIdentityChanged
	}
	return c.readFile(ctx, cluster, agentTarget{name: name, namespace: namespace, uid: uid}, path, limit)
}

func (c *AgentClient) readFile(ctx context.Context, cluster string, target agentTarget, path string, limit int64) ([]byte, error) {
	query := url.Values{"path": {path}}.Encode()
	resp, cancel, err := c.get(ctx, cluster, target, "/files/read", query, "*/*")
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = resp.Body.Close() }()
	var data []byte
	switch resp.StatusCode {
	case http.StatusOK:
		data, err = io.ReadAll(io.LimitReader(resp.Body, limit))
		if err != nil {
			return nil, fmt.Errorf("agent GET /files/read: read: %w", err)
		}
	case http.StatusNotFound:
		err = ErrAgentFileNotFound
	default:
		return nil, fmt.Errorf("agent GET /files/read: status %d", resp.StatusCode)
	}
	if !StreamAuthorized(ctx) {
		return nil, errors.New("file access changed")
	}
	if _, err := currentReadPolicy(ctx, path); err != nil {
		return nil, err
	}
	return data, err
}

// An internal status read is an exact file read too. A live content.view
// grant alone cannot authorize the helper file after file access changes.
func currentReadPolicy(ctx context.Context, path string) (string, error) {
	prior, bound := access.ServerFrom(ctx)
	rt := access.RuntimeFrom(ctx)
	if !bound && rt == nil {
		return "", nil
	}
	denied := errors.New("file access changed")
	entry, ok := sa.CanonicalFilePath(path)
	if !bound || rt == nil || rt.Store == nil || !ok || entry == "." {
		return "", denied
	}
	policy, ok := prior.Snapshot.FilePolicy(ctx, prior.Server, false)
	if !ok || !policy.Allows("files.read", entry) {
		return "", denied
	}
	t := prior.Server.Target
	live, err := rt.RecoveryBinding(ctx, prior.Snapshot.UserID, t.Cluster, t.Namespace, t.Name, t.UID)
	if err != nil || live.Server.Target.RegistrationUID != t.RegistrationUID || live.Server.Target.NamespaceUID != t.NamespaceUID ||
		!prior.Server.SameContentPolicy(live.Server) {
		return "", denied
	}
	current, ok := live.Snapshot.FilePolicy(ctx, live.Server, false)
	if !ok || !current.Allows("files.read", entry) {
		return "", denied
	}
	// The receiving agent only needs this path, regardless of broader grants.
	return (sa.FilePolicy{UID: t.UID, Allow: map[string][]sa.Selector{"files.read": {{Path: entry, Mode: "exact"}}}}).Encode()
}

// get resolves the target and performs one GET. The caller must cancel
// after it has finished with the response body.
func (c *AgentClient) get(ctx context.Context, cluster string, target agentTarget, path, rawQuery, accept string) (*http.Response, context.CancelFunc, error) {
	if err := target.validate(); err != nil {
		return nil, nil, err
	}
	transport := c.transport
	cluster = strings.TrimSpace(cluster)
	if cluster != "" && cluster != scope.DefaultCluster {
		if c.gateway == nil || c.gateway.registry == nil {
			return nil, nil, errGatewayUnavailable
		}
		_, remote, err := c.gateway.resolve(ctx, cluster, target)
		if err != nil {
			return nil, nil, err
		}
		transport, target.uid = remote, remote.target.UID
	} else if c.gateway != nil && c.gateway.registry != nil {
		var err error
		target, err = localAgentTarget(ctx, c.gateway.registry.Default(), target)
		if err != nil {
			return nil, nil, err
		}
	} else if bound, ok := rbac.BoundServerIdentity(ctx); ok {
		// Legacy clients lack a registry, but can still enforce the exact
		// ownership grant at the receiving agent's UID route.
		if target.uid != "" && target.uid != bound.UID {
			return nil, nil, rbac.ErrServerIdentityChanged
		}
		if err := rbac.ValidateServerIdentity(ctx, scope.DefaultCluster, target.namespace, target.name, bound.UID); err != nil {
			return nil, nil, err
		}
		target.uid = bound.UID
	}
	if transport == nil {
		return nil, nil, errors.New("agent mTLS not configured")
	}
	if !StreamAuthorized(ctx) {
		return nil, nil, errors.New("agent access changed")
	}
	var filePolicy string
	if b, bound := access.ServerFrom(ctx); bound && path == "/files/read" {
		q, err := url.ParseQuery(rawQuery)
		if err != nil || len(q["path"]) != 1 || target.uid == "" || b.Server.Target.UID != target.uid {
			return nil, nil, errors.New("invalid file selection")
		}
		filePolicy, err = currentReadPolicy(ctx, q.Get("path"))
		if err != nil {
			return nil, nil, err
		}
		path = "/scoped/files/read"
	}
	// Match the historical bound on internal one-shot reads for gateways too.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	resp, err := transport.Do(ctx, agentRequest{
		target: target, filePolicy: filePolicy,
		method: http.MethodGet, path: path, rawQuery: rawQuery,
		header: http.Header{"Accept": {accept}},
	})
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("agent GET %s: %w", path, err)
	}
	return resp, cancel, nil
}

// agentHostFor is the in-cluster DNS + port of a server's agent sidecar —
// the operator maintains the <gs>-agent ClusterIP Service; the agent
// listens on :8090.
func agentHostFor(name, namespace string) string {
	return fmt.Sprintf("%s-agent.%s.svc.cluster.local:8090", name, namespace)
}
