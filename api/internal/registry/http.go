package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// providerKeyHeaders are the API-key headers keyed providers send (CurseForge
// x-api-key, Nexus apikey). Go keeps custom headers on a redirect to another
// host, so stripKeysOnHostChange removes them there.
var providerKeyHeaders = []string{"x-api-key", "apikey"}

// stripKeysOnHostChange is the registry client's CheckRedirect: it keeps Go's
// 10-redirect limit and drops provider API keys when a redirect leaves the
// host of the original request.
func stripKeysOnHostChange(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		for _, h := range providerKeyHeaders {
			req.Header.Del(h)
		}
	}
	return nil
}

// Response-body caps. Modrinth search/version responses are small;
// Thunderstore's per-community package list is the whole catalog (~150 MB
// for Valheim), so it gets a far larger ceiling. The Thunderstore engine
// stream-decodes within this bound, so the cap limits bytes read, not
// resident memory.
const (
	defaultMaxRespBytes = 8 << 20   // 8 MiB
	tsMaxRespBytes      = 320 << 20 // 320 MiB
)

// httpGetJSON GETs rawURL and decodes a JSON body into v, capping the body
// at maxBytes. The destination address is checked at dial time by the
// client's netguard policy (see NewSet).
func httpGetJSON(ctx context.Context, client *http.Client, userAgent, rawURL string, v any, maxBytes int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("registry request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return sanitizeUpstreamErr("registry GET", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registry GET: upstream status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBytes)).Decode(v); err != nil {
		return fmt.Errorf("registry decode: %w", err)
	}
	return nil
}

// sanitizeUpstreamErr wraps a client.Do failure for safe logging/response
// use. Some providers (Steam) take their API key as a query parameter, and
// Go's *url.Error.Error() embeds the full request URL — query string
// included — so a raw transport error (DNS blip, TLS failure, timeout,
// connection refused) can otherwise carry an admin's API key straight into
// an HTTP error response body (httperr.WriteCode) or a log line that flows
// to the audit/syslog/S3 sinks. Redact the query/fragment before the error
// is ever formatted into a string, while preserving the *url.Error type
// (via a copy) so callers that type-assert it (e.g. for Timeout()) still
// can.
func sanitizeUpstreamErr(prefix string, err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		redacted := *uerr
		if u, parseErr := url.Parse(uerr.URL); parseErr == nil {
			u.RawQuery = ""
			u.Fragment = ""
			redacted.URL = u.String()
		} else {
			redacted.URL = "[redacted]"
		}
		return fmt.Errorf("%s: %w", prefix, &redacted)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}
