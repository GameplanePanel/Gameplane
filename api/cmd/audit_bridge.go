package main

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
)

const (
	// bridgeService is the Service of the audit syslog bridge add-on.
	bridgeService = "gameplane-audit-syslog-bridge"
	// bridgeAuthFile is where the chart mounts the token the add-on generated,
	// as an optional Secret volume, so reading it needs no Kubernetes access.
	bridgeAuthFile = "/etc/gameplane/addon-secrets/audit-syslog-bridge/token"
)

// bridgeTarget is the audit webhook receiver while no URL is configured: the
// audit syslog bridge add-on (spec 058), when it is installed.
type bridgeTarget struct {
	namespace string
	status    func() addon.Status
	// auth is the configured Authorization header (api.audit.webhook.authSecretRef).
	// It wins over the generated token: such a bridge was given the same Secret.
	auth      string
	tokenFile string
	logger    *slog.Logger

	mu    sync.Mutex
	token string // last token read
}

// current returns the add-on's address and token, or no receiver. The record
// is a ConfigMap, not a setting of this process, so its address counts only
// when it is the bridge's own Service in this namespace: nothing else may get
// events or the token. The bridge refuses every event without a token, so an
// add-on whose token is not there yet gets none, but what waits for it is
// kept. The same goes for an add-on from before the move to mTLS, which names
// a plain address: its events wait until it is upgraded.
func (b *bridgeTarget) current() audit.WebhookTarget {
	status := b.status()
	if !status.Usable() || status.Record.Bridge == nil {
		return audit.WebhookTarget{}
	}
	url := strings.TrimSpace(status.Record.Bridge.WebhookURL)
	rest, plain := strings.CutPrefix(url, "http://")
	if plain {
		url = "https://" + rest
	}
	if !bundledServiceURL(url, bridgeService, b.namespace) {
		return audit.WebhookTarget{}
	}
	if plain {
		return audit.WebhookTarget{Waiting: true}
	}
	auth := b.auth
	if auth == "" {
		auth = b.readToken()
	}
	if auth == "" {
		return audit.WebhookTarget{Waiting: true}
	}
	return audit.WebhookTarget{URL: url, Auth: auth}
}

// readToken reads the mounted token. A read that fails keeps the last one.
func (b *bridgeTarget) readToken() string {
	raw, err := os.ReadFile(b.tokenFile)
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case err == nil:
		b.token = strings.TrimSpace(string(raw))
	case errors.Is(err, fs.ErrNotExist):
		b.token = ""
	default:
		b.logger.Warn("audit syslog bridge token not read, keeping the last one", "err", err)
	}
	return b.token
}
