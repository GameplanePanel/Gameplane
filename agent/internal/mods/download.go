package mods

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/netguard"
)

// Stream a validated URL into a new file under the selected mods root.
func (h *handler) downloadToTemp(ctx context.Context, root *os.Root, rawURL string) (*modTemp, int64, error) {
	// Validate the URL scheme and host in this function, on the parsed URL
	// that is actually used, even though the caller has already checked.
	// This makes the SSRF guard explicit to CodeQL's taint analysis.
	// The caller-side checks (install() validates scheme and hostAllowed)
	// remain in place for defense-in-depth.
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		if err != nil {
			return nil, 0, fmt.Errorf("parse url: %w", err)
		}
		return nil, 0, errors.New("invalid url scheme or host")
	}
	if !hostAllowed(u.Hostname(), h.allowed) {
		return nil, 0, errHostNotAllowed
	}
	// Both attempts and the retry delay share one download timeout.
	if h.client.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, h.client.Timeout)
		defer cancel()
	}
	// Build the request from the validated *url.URL rather than from rawURL,
	// so the value that reaches the client is the one the checks above ran
	// against. http.NewRequestWithContext would re-parse rawURL to the same
	// URL, so this is behaviourally identical; it exists so the sanitized
	// value is what flows into the request.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, 0, redactURLErr(err)
	}
	if h.client.Jar == nil && retryModDownload(u, resp) {
		_ = resp.Body.Close()
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		resp, err = h.client.Do(req.Clone(ctx))
		if err != nil {
			return nil, 0, redactURLErr(err)
		}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	if resp.ContentLength > h.maxBytes {
		return nil, 0, errTooLarge
	}

	tmp, err := newModTemp(root, ".dl-")
	if err != nil {
		return nil, 0, err
	}
	n, err := io.Copy(tmp.file, io.LimitReader(resp.Body, h.maxBytes+1))
	if err == nil && n > h.maxBytes {
		err = errTooLarge
	}
	if err != nil {
		tmp.discard()
		return nil, 0, err
	}
	return tmp, n, nil
}

// Only the original anonymous GET can repeat before any bytes are consumed.
// Redirects and credentialed requests are never replayed.
func retryModDownload(u *url.URL, resp *http.Response) bool {
	if u == nil || resp == nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	switch resp.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
	default:
		return false
	}
	req := resp.Request
	return len(resp.Header.Values("Retry-After")) == 0 &&
		req != nil && req.Method == http.MethodGet && req.Response == nil && req.URL != nil && req.URL.String() == u.String() &&
		len(req.Header.Values("Authorization")) == 0 && len(req.Header.Values("Cookie")) == 0
}

func (h *handler) downloadInto(ctx context.Context, p modPublication, rawURL string) (int64, error) {
	// Avoid fetching an existing mod. Publication still enforces atomic
	// no-replace if another writer creates the destination during download.
	if p.exclusive {
		if _, err := p.root.Lstat(p.name); err == nil {
			return 0, os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return 0, fmt.Errorf("check mod destination: %w", err)
		}
	}
	tmp, n, err := h.downloadToTemp(ctx, p.root, rawURL)
	if err != nil {
		return 0, err
	}
	defer tmp.discard()
	if err := p.installTemp(ctx, tmp, h.extract, h.maxBytes); err != nil {
		return 0, err
	}
	return n, nil
}

// modPortalPath is where mod-portal credentials are mounted, organized
// by provider. The agent tries to read username and token files for the
// requested provider; missing files are treated gracefully. Must stay in
// lockstep with the operator's copy in gameserver_modcreds.go.
// Package var so tests can override it.
var modPortalPath = "/etc/gameplane/mod-creds"

// redactURLErr strips the query from the URL embedded in a *url.Error so
// credentials injected for mod-portal downloads can never reach logs.
// Mutates in place to preserve the errors.Is/As chain.
func redactURLErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil {
			u.User = nil
			u.Fragment = ""
			u.RawQuery = ""
			ue.URL = u.String()
		}
	}
	return err
}

// factorioReleaseID is the hash that ends a mod portal download link.
var factorioReleaseID = regexp.MustCompile(`^[0-9a-fA-F]+$`)

// isFactorioDownload reports whether u is a mod portal download link,
// https://mods.factorio.com/download/<mod>/<release id>. The caller chooses
// both the URL and the provider, so the portal credentials go to no other
// page: one that echoes its query string would be saved as a "mod" and hand
// the token to anyone who can read the server's files.
func isFactorioDownload(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Host, "mods.factorio.com") {
		return false
	}
	// u.Path is decoded, so an encoded slash or dot segment is seen here too.
	parts := strings.Split(u.Path, "/")
	return len(parts) == 4 && parts[0] == "" && parts[1] == "download" &&
		parts[2] != "" && parts[2] != "." && parts[2] != ".." &&
		factorioReleaseID.MatchString(parts[3])
}

// injectModCreds appends username and token query parameters to the URL
// for providers that have credentials mounted. Missing or unreadable
// credential files are ignored, and the URL is returned unchanged.
// Credentials are only injected when provider=="factorio" and the URL is a
// mod portal download link (isFactorioDownload).
func injectModCreds(urlStr, provider string) string {
	if provider != "factorio" {
		// Only factorio currently needs credentials.
		return urlStr
	}

	// Parse the URL first to validate the hostname and ensure injection is safe.
	u, err := url.Parse(urlStr)
	if err != nil {
		// Should not happen (URL was already validated), but be safe.
		return urlStr
	}
	if !isFactorioDownload(u) {
		return urlStr
	}

	credsPath := fmt.Sprintf("%s/%s", modPortalPath, provider)
	username, err := os.ReadFile(fmt.Sprintf("%s/username", credsPath))
	if err != nil {
		// Credentials not available; download without auth.
		return urlStr
	}
	token, err := os.ReadFile(fmt.Sprintf("%s/token", credsPath))
	if err != nil {
		// Token missing; skip auth even if username exists.
		return urlStr
	}

	usernameStr := strings.TrimSpace(string(username))
	tokenStr := strings.TrimSpace(string(token))
	if usernameStr == "" || tokenStr == "" {
		// Empty credentials; skip auth.
		return urlStr
	}

	// Append credentials as query parameters. Re-parse the URL so we can
	// safely modify the query string without corrupting existing params.
	q := u.Query()
	q.Set("username", usernameStr)
	q.Set("token", tokenStr)
	u.RawQuery = q.Encode()
	return u.String()
}

// hostAllowed matches host against the allowlist: an exact hostname, or a
// leading-dot suffix (".example.com") matching that domain and any
// subdomain. Comparison is case-insensitive.
func hostAllowed(host string, allowed []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, a := range allowed {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if strings.HasPrefix(a, ".") {
			if host == a[1:] || strings.HasSuffix(host, a) {
				return true
			}
			continue
		}
		if host == a {
			return true
		}
	}
	return false
}

var (
	errTooLarge       = errors.New("download exceeds size limit")
	errHostNotAllowed = errors.New("redirect host not allowed")
	errBadArchive     = errors.New("not a valid archive")
	errSymlinkEntry   = errors.New("symlink archive entry")
)

// ssrfPolicy decides whether the agent may dial an address. It defaults to
// the shared public-only policy (netguard.IsPublic) and is a package var only
// so tests can permit loopback to reach an httptest server.
var ssrfPolicy = netguard.IsPublic

// newSafeClient builds an HTTP client that refuses to connect to non-public
// addresses (the shared SSRF guard, applied to the actual dialed IP so DNS
// rebinding can't slip past the host allowlist) and re-checks the host
// allowlist on every redirect (which the shared client leaves to the caller).
func newSafeClient(allowed []string) *http.Client {
	client := netguard.HTTPClient(2*time.Minute, ssrfPolicy)
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if !hostAllowed(req.URL.Hostname(), allowed) {
			return errHostNotAllowed
		}
		// Go copies Referer onto redirects, and a Factorio download URL
		// carries the account's username and token in its query string.
		req.Header.Del("Referer")
		return nil
	}
	return client
}
