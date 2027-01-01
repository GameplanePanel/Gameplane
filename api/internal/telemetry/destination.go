package telemetry

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/GameplanePanel/gameplane/netguard"
)

// DefaultEndpoint is the project default telemetry destination, ruled in
// specs/done_022-default-telemetry-dashboard/OPEN-DECISIONS.md OD-1. It must stay
// an https URL (hack/check-telemetry-default.sh enforces this in CI).
const DefaultEndpoint = "https://telemetry.gameplane.net/ingest"

// Destination kinds, in the order ResolveDestination considers them.
const (
	// KindDisabled is a hard off set by the operator; nothing is ever sent.
	KindDisabled = "disabled"
	// KindBundled is the in-cluster receiver of the telemetry receiver add-on.
	KindBundled = "bundled"
	// KindCustom is an operator-supplied endpoint.
	KindCustom = "custom"
	// KindDefault is the project default, DefaultEndpoint.
	KindDefault = "default"
	// KindNone means no destination is in effect, so nothing is sent.
	KindNone = "none"
)

// Destination is where reports go. URL is empty for the disabled and none
// kinds. Host is the URL's host (with any port), safe to show to admins.
type Destination struct {
	Kind string
	URL  string
	Host string
}

// ResolveDestination picks the one destination for this process from the
// operator's settings, first match wins: disabled, then bundled (an endpoint
// plus the chart's bundled marker), then custom (any endpoint), then the
// project default when DefaultEndpoint is set, otherwise none. Custom and
// default endpoints must use https; any other scheme is an error so a typo
// can't send reports (and an ingest token) in clear text.
func ResolveDestination(disabled bool, endpoint string, bundled bool) (Destination, error) {
	return resolveDestination(disabled, endpoint, bundled, DefaultEndpoint)
}

// resolveDestination is ResolveDestination with the project default passed
// in, so the default branches can be exercised without editing the constant.
func resolveDestination(disabled bool, endpoint string, bundled bool, defaultEndpoint string) (Destination, error) {
	endpoint = strings.TrimSpace(endpoint)
	switch {
	case disabled:
		return Destination{Kind: KindDisabled}, nil
	case endpoint != "" && bundled:
		return Destination{Kind: KindBundled, URL: endpoint, Host: hostOf(endpoint)}, nil
	case endpoint != "":
		// A custom endpoint may carry an ingest token, so it must be https
		// (docs/security.md "URLs that carry credentials"). The chart's
		// bundled in-cluster receiver above is called over mTLS and refused
		// otherwise (Config.Bundled).
		if err := netguard.RequireHTTPS(endpoint); err != nil {
			return Destination{}, fmt.Errorf("telemetry endpoint %q must be an https URL: %w", endpoint, err)
		}
		return Destination{Kind: KindCustom, URL: endpoint, Host: hostOf(endpoint)}, nil
	case defaultEndpoint != "":
		u, err := url.Parse(defaultEndpoint)
		if err != nil {
			return Destination{}, fmt.Errorf("default telemetry endpoint: %w", err)
		}
		if u.Scheme != "https" || u.Host == "" {
			return Destination{}, fmt.Errorf("default telemetry endpoint %q must be an https URL", defaultEndpoint)
		}
		return Destination{Kind: KindDefault, URL: defaultEndpoint, Host: u.Host}, nil
	default:
		return Destination{Kind: KindNone}, nil
	}
}

// Follow returns the destination in effect now. Reports go to the telemetry
// receiver add-on of this install (spec 058) while one is installed and the
// operator named no endpoint: base is what ResolveDestination chose at
// startup, and only its default kind gives way. ingestURL returns the address
// in the add-on's presence record, or "" when no add-on is installed; it is
// called on every use, so the add-on takes effect without a restart.
//
// The record is a ConfigMap, not a setting of this process, so its address is
// trusted only when it is the receiver's own Service in namespace: nothing
// else may get reports or the ingest token. The address must be https, which
// it is not in the record of an add-on from before the move to mTLS. With any
// other record reports wait: whoever installed a receiver of their own must
// not find their reports at the project default.
func Follow(base Destination, namespace string, ingestURL func() string) func() Destination {
	return func() Destination {
		if base.Kind != KindDefault && base.Kind != KindNone {
			return base
		}
		endpoint := strings.TrimSpace(ingestURL())
		if endpoint == "" {
			return base
		}
		if !receiverServiceURL(endpoint, namespace) {
			return Destination{Kind: KindNone}
		}
		return Destination{Kind: KindBundled, URL: endpoint, Host: hostOf(endpoint)}
	}
}

// ReceiverService is the Service name of the telemetry receiver add-on.
const ReceiverService = "gameplane-telemetry-receiver"

// receiverServiceURL reports whether raw is the https URL of the receiver
// add-on's Service in namespace.
func receiverServiceURL(raw, namespace string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && namespace != "" &&
		u.Hostname() == ReceiverService+"."+namespace+".svc"
}

// hostOf returns the host of rawURL, or "" when it doesn't parse. The bundled
// endpoint is set by the chart and not checked, so a bad one is not an error
// here.
func hostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Host
}
