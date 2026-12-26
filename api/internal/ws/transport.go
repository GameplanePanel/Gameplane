package ws

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/coder/websocket"

	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// agentTarget identifies a server within the cluster served by a transport.
// The caller selects and authorizes the cluster before using the transport.
type agentTarget struct {
	name      string
	namespace string
	uid       string
}

func (t agentTarget) validate() error {
	if !isDNS1123Label(t.namespace) || !isDNS1123Label(t.name) {
		return errors.New("invalid namespace or pod name")
	}
	return nil
}

// agentRequest contains only the agent operation, never a caller-supplied
// destination URL. Proxy handlers remain responsible for body limits.
type agentRequest struct {
	target     agentTarget
	filePolicy string
	method     string
	path       string
	rawQuery   string
	header     http.Header
	body       io.Reader
	// contentLength is the caller's declared body size. Zero means unknown,
	// so the outgoing request keeps the length net/http derives from body.
	contentLength int64
}

// applyContentLength forwards a known body length so the agent's free-space
// and size pre-checks see the real size instead of a chunked body.
func (operation agentRequest) applyContentLength(req *http.Request) {
	if operation.contentLength > 0 {
		req.ContentLength = operation.contentLength
	}
}

// agentTransport separates agent operations from their network route. A
// transport is scoped to one cluster; a missing remote transport must never
// fall back to the local one. The initial implementation preserves the
// existing direct connection inside the home cluster.
type agentTransport interface {
	Do(context.Context, agentRequest) (*http.Response, error)
	Dial(context.Context, agentTarget, string, string) (*websocket.Conn, *http.Response, error)
}

// filterAllowedQueryParams builds a query string from the input rawQuery,
// keeping only the specified allowed keys. This prevents callers from
// injecting unauthorized parameters into agent operations.
func filterAllowedQueryParams(rawQuery string, allowedKeys []string) string {
	if rawQuery == "" {
		return ""
	}
	parsed, err := url.Parse("?" + rawQuery)
	if err != nil {
		return ""
	}
	filtered := url.Values{}
	for _, key := range allowedKeys {
		if values, ok := parsed.Query()[key]; ok {
			filtered[key] = values
		}
	}
	return filtered.Encode()
}

type directAgentTransport struct {
	http   *http.Client
	hostFn func(name, namespace string) string
}

func newDirectAgentTransport(tlsCfg *tls.Config, timeout time.Duration) *directAgentTransport {
	return directTransport(&http.Transport{TLSClientConfig: tlsCfg}, timeout)
}

func directTransport(transport *http.Transport, timeout time.Duration) *directAgentTransport {
	return &directAgentTransport{
		http: &http.Client{
			Timeout:   timeout,
			Transport: transport,
			// Agent operations must stay on the selected server. A redirect
			// must not send credentials or a mutation to another destination.
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		hostFn: agentHostFor,
	}
}

func (t *directAgentTransport) endpoint(target agentTarget, scheme, path, rawQuery string) (string, error) {
	if err := target.validate(); err != nil {
		return "", err
	}
	if target.uid != "" {
		// Reuse the agent's existing UID guard, including when service DNS
		// changes to a replacement pod after the API's authorization read.
		if _, err := gatewayprotocol.Path(gatewayprotocol.Target{Cluster: scope.DefaultCluster,
			Namespace: target.namespace, Name: target.name, UID: target.uid}, path); err != nil {
			return "", err
		}
		path = "/v1/targets/" + target.uid + path
	}
	// Paths originate from registered operations, not from user input. Keeping
	// query and path separate prevents a query from replacing the authority.
	u := &url.URL{
		Scheme:   scheme,
		Host:     t.hostFn(target.name, target.namespace),
		Path:     path,
		RawQuery: rawQuery,
	}
	return u.String(), nil
}

func (t *directAgentTransport) Do(ctx context.Context, operation agentRequest) (*http.Response, error) {
	if gatewayprotocol.Streaming(operation.path) {
		return nil, errors.New("WebSocket upgrade required")
	}
	endpoint, err := t.endpoint(operation.target, "https", operation.path, operation.rawQuery)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, operation.method, endpoint, operation.body)
	if err != nil {
		return nil, err
	}
	operation.applyContentLength(req)
	// Keep browser session material out of agents even for internal callers.
	copyProxyHeaders(req.Header, operation.header)
	operation.applyFilePolicy(req.Header)
	return t.http.Do(req)
}

// Replay options only apply to the history-capable log endpoint.
func streamQuery(path, raw string) string {
	if path != "/logs/tail" {
		return ""
	}
	return filterAllowedQueryParams(raw, []string{"from", "tail"})
}

func (t *directAgentTransport) Dial(ctx context.Context, target agentTarget, path string, rawQuery string) (*websocket.Conn, *http.Response, error) {
	if !gatewayprotocol.Streaming(path) {
		return nil, nil, errors.New("unsupported agent stream")
	}
	endpoint, err := t.endpoint(target, "wss", path, streamQuery(path, rawQuery))
	if err != nil {
		return nil, nil, err
	}
	return websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: t.http})
}
