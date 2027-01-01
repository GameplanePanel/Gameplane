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
	"github.com/GameplanePanel/gameplane/pki"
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

// WithCaller makes the client show the API's own certificate to local agents.
// A nil caller changes nothing.
func (c *AgentClient) WithCaller(caller *pki.ServerCaller) *AgentClient {
	if caller != nil {
		c.transport = directTransport(caller.Transport(), 15*time.Second)
	}
	return c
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
	b, bound := access.ServerFrom(ctx)
	if !bound || path != gatewayprotocol.ScopedMods ||
		b.Snapshot.Decide(access.Request{Action: "content.view", Operation: access.Projection("content.view")}, b.Server.Gates(ctx)).Status != access.Permitted {
		return errors.New("invalid scoped manifest route")
	}
	read, err := c.boundRead(ctx, cluster, name, namespace)
	if err != nil {
		return err
	}
	resp, cancel, err := c.get(ctx, read, path, "", "application/json", "")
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
	if !read.current(ctx) {
		return errors.New("manifest access changed")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("agent GET %s: decode: %w", path, err)
	}
	return nil
}

// ErrAgentFileNotFound is returned by ReadFileForCluster when the agent
// answers 404 for the requested path.
var ErrAgentFileNotFound = errors.New("agent file not found")

// ReadFileForCluster reads at most limit bytes of one permitted file. The
// agent receives only the exact selector needed for this read.
func (c *AgentClient) ReadFileForCluster(ctx context.Context, cluster, name, namespace, path string, limit int64) ([]byte, error) {
	read, err := c.boundRead(ctx, cluster, name, namespace)
	if err != nil {
		return nil, err
	}
	read.current = func(check context.Context) bool {
		return StreamAuthorized(check) && currentReadAllowed(check, path)
	}
	return c.readFile(ctx, read, path, limit)
}

func (c *AgentClient) readFile(ctx context.Context, read agentRead, path string, limit int64) ([]byte, error) {
	entry, ok := sa.CanonicalFilePath(path)
	if !ok || entry == "." || limit <= 0 {
		return nil, errors.New("invalid file selection")
	}
	policy, err := (sa.FilePolicy{UID: read.target.uid, Allow: map[string][]sa.Selector{"files.read": {{Path: entry, Mode: "exact"}}}}).Encode()
	if err != nil {
		return nil, err
	}
	query := url.Values{"path": {path}}.Encode()
	resp, cancel, err := c.get(ctx, read, "/scoped/files/read", query, "*/*", policy)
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
	if !read.current(ctx) {
		return nil, errors.New("file access changed")
	}
	return data, err
}

// Check the original and live decisions for the same content policy before
// issuing a missing-file read and again before releasing any response.
func currentReadAllowed(ctx context.Context, path string) bool {
	prior, bound := access.ServerFrom(ctx)
	rt := access.RuntimeFrom(ctx)
	entry, ok := sa.CanonicalFilePath(path)
	if !bound || rt == nil || rt.Store == nil || !ok || entry == "." {
		return false
	}
	policy, ok := prior.Snapshot.FilePolicy(ctx, prior.Server, false)
	if !ok || !policy.Allows("files.read", entry) {
		return false
	}
	t := prior.Server.Target
	live, err := rt.RecoveryBinding(ctx, prior.Snapshot.UserID, t.Cluster, t.Namespace, t.Name, t.UID)
	if err != nil || live.Server.Target.RegistrationUID != t.RegistrationUID || live.Server.Target.NamespaceUID != t.NamespaceUID ||
		!prior.Server.SameContentPolicy(live.Server) {
		return false
	}
	current, ok := live.Snapshot.FilePolicy(ctx, live.Server, false)
	return ok && current.Allows("files.read", entry) && ctx.Err() == nil
}

type agentRead struct {
	target                agentTarget
	cluster, registration string
	client                *kube.Client
	current               func(context.Context) bool
}

func (c *AgentClient) boundRead(ctx context.Context, cluster, name, namespace string) (agentRead, error) {
	cluster = strings.TrimSpace(cluster)
	if cluster == "" {
		cluster = scope.DefaultCluster
	}
	b, rt, bound := streamBinding(ctx)
	t := b.Server.Target
	if !bound || c.gateway != nil && c.gateway.registry != rt.Registry ||
		rbac.ValidateServerIdentity(ctx, cluster, namespace, name, t.UID) != nil {
		return agentRead{}, rbac.ErrServerIdentityChanged
	}
	k, ok := rt.Registry.Get(cluster)
	if !ok || k == nil {
		return agentRead{}, scope.ErrForbiddenCluster
	}
	return agentRead{
		target:  agentTarget{name: name, namespace: namespace, uid: t.UID},
		cluster: cluster, registration: t.RegistrationUID, client: k, current: StreamAuthorized,
	}, nil
}

func (c *AgentClient) get(ctx context.Context, read agentRead, path, rawQuery, accept, filePolicy string) (*http.Response, context.CancelFunc, error) {
	target := read.target
	if err := target.validate(); err != nil {
		return nil, nil, err
	}
	if target.uid == "" || read.registration == "" || read.client == nil || read.current == nil {
		return nil, nil, rbac.ErrServerIdentityChanged
	}
	transport := c.transport
	if read.cluster != scope.DefaultCluster {
		if c.gateway == nil || c.gateway.registry == nil {
			return nil, nil, errGatewayUnavailable
		}
		client, remote, err := c.gateway.resolveRegistered(ctx, read.cluster, target, read.registration)
		if err != nil {
			return nil, nil, err
		}
		if client != read.client || remote.target.UID != target.uid {
			return nil, nil, rbac.ErrServerIdentityChanged
		}
		transport = remote
	} else if _, err := localAgentTarget(ctx, read.client, target); err != nil {
		return nil, nil, err
	}
	if transport == nil {
		return nil, nil, errors.New("agent mTLS not configured")
	}
	if !read.current(ctx) {
		return nil, nil, errors.New("agent access changed")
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
