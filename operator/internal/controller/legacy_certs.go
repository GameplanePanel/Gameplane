package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

// Phases of an install, in the ConfigMap issuer.LegacyStatus under "phase".
const (
	phaseInstallOnly = "install-only"
	phaseTransition  = "transition"
	// phaseUnknown is written when the state could not be read. Nothing may
	// take it for a finished transition.
	phaseUnknown = "unknown"
)

const (
	// maxLegacyDependents bounds the list. The total counts all of them.
	maxLegacyDependents = 200
	legacyInterval      = 15 * time.Second
)

var legacyDependentsDesc = prometheus.NewDesc(
	"gameplane_pki_legacy_dependents",
	"Parts that still run on a certificate of the CA from before the install CA.",
	[]string{"role"}, nil,
)

// legacyDependent is one part of a game server that has to move to the
// install CA.
type legacyDependent struct {
	namespace, server string
	role              pki.Role
}

func (d legacyDependent) String() string {
	return d.namespace + "/" + d.server + "/" + string(d.role)
}

// legacyState is what an install still has from before the install CA.
type legacyState struct {
	// authorities are the fingerprints of the old CAs.
	authorities []string
	// dependents are the parts that still run on a certificate of an old CA.
	dependents []legacyDependent
}

// status returns the content of the ConfigMap. A nil state is not known.
func (l *legacyState) status() map[string]string {
	if l == nil {
		return map[string]string{"phase": phaseUnknown, "legacyAuthorities": "", "legacyDependents": "", "legacyDependentsTotal": ""}
	}
	phase := phaseInstallOnly
	if len(l.authorities)+len(l.dependents) > 0 {
		phase = phaseTransition
	}
	names := make([]string, 0, len(l.dependents))
	for _, d := range l.dependents {
		names = append(names, d.String())
	}
	slices.Sort(names)
	names = names[:min(len(names), maxLegacyDependents)]
	return map[string]string{
		"phase":                 phase,
		"legacyAuthorities":     strings.Join(slices.Sorted(slices.Values(l.authorities)), "\n"),
		"legacyDependents":      strings.Join(names, "\n"),
		"legacyDependentsTotal": strconv.Itoa(len(l.dependents)),
	}
}

// LegacyReporter says how far an upgraded install has moved to the install
// CA: in a ConfigMap for people and the next release, and in a metric.
type LegacyReporter struct {
	// Reader must serve GameServers and Secrets from a cache: every pass asks.
	Reader client.Reader
	// Status reads the issuer's status from the API server.
	Status    client.Reader
	Publisher interface {
		Publish(ctx context.Context, name string, data map[string]string) error
	}
	// Namespace is the release namespace.
	Namespace string
	// CANamespace and CAName name the agent CA of an older release.
	CANamespace, CAName string
	// Namespaces are those of the managed game servers. Empty means all.
	Namespaces []string

	lastError string
	written   map[string]string
	writtenAt time.Time

	mu    sync.Mutex
	state *legacyState
}

// Run reports until ctx ends. A problem is logged once, not on every pass.
func (r *LegacyReporter) Run(ctx context.Context) error {
	log := ctrl.Log.WithName("pki")
	ticker := time.NewTicker(legacyInterval)
	defer ticker.Stop()
	for {
		text := ""
		if err := r.pass(ctx); err != nil {
			text = err.Error()
			if text != r.lastError && ctx.Err() == nil {
				log.Error(err, "cannot say what still depends on the old certificate authority")
			}
		}
		r.lastError = text
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (r *LegacyReporter) pass(ctx context.Context) error {
	state, readErr := r.read(ctx)
	r.mu.Lock()
	r.state = state
	r.mu.Unlock()

	status := state.status()
	// Once an hour it is written anyway, in case somebody edited it.
	if maps.Equal(status, r.written) && time.Since(r.writtenAt) < time.Hour {
		return readErr
	}
	if err := r.Publisher.Publish(ctx, issuer.LegacyStatus, status); err != nil {
		return errors.Join(readErr, fmt.Errorf("publish %s: %w", issuer.LegacyStatus, err))
	}
	r.written, r.writtenAt = status, time.Now()
	return readErr
}

func (r *LegacyReporter) read(ctx context.Context) (*legacyState, error) {
	seen := &legacyState{}
	var old corev1.Secret
	err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.CANamespace, Name: r.CAName}, &old)
	if client.IgnoreNotFound(err) != nil {
		return nil, fmt.Errorf("get agent CA Secret %s/%s: %w", r.CANamespace, r.CAName, err)
	}
	if err == nil {
		// An unreadable old CA is still there, so it is reported too.
		authority, err := pki.FingerprintOf(old.Data["ca.crt"])
		if err != nil {
			authority = "unreadable"
		}
		// A supplied CA that signed the old certificates too is the install
		// CA, not an old one.
		current, err := r.installCA(ctx)
		if err != nil {
			return nil, err
		}
		if authority != current {
			seen.authorities = []string{authority}
		}
	}

	var servers gameplanev1alpha1.GameServerList
	if err := r.Reader.List(ctx, &servers); err != nil {
		return nil, fmt.Errorf("list game servers: %w", err)
	}
	for i := range servers.Items {
		gs := &servers.Items[i]
		if !manages(r.Namespaces, gs.Namespace) {
			continue
		}
		var sec corev1.Secret
		key := types.NamespacedName{Namespace: gs.Namespace, Name: agentTLSSecretName(gs)}
		if err := r.Reader.Get(ctx, key, &sec); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("get agent TLS Secret %s: %w", key, err)
		}
		if unidentifiedCertificate(sec.Data[corev1.TLSCertKey]) {
			seen.dependents = append(seen.dependents, legacyDependent{gs.Namespace, gs.Name, pki.RoleAgent})
		}
	}
	return seen, nil
}

func (r *LegacyReporter) installCA(ctx context.Context) (string, error) {
	var status corev1.ConfigMap
	if err := r.Status.Get(ctx, types.NamespacedName{Namespace: r.Namespace, Name: issuer.Status}, &status); err != nil {
		return "", fmt.Errorf("get %s: %w", issuer.Status, err)
	}
	fingerprint := status.Data["installCAFingerprint"]
	if fingerprint == "" {
		return "", fmt.Errorf("%s names no install CA: %s", issuer.Status, status.Data["problem"])
	}
	return fingerprint, nil
}

// Describe implements prometheus.Collector.
func (r *LegacyReporter) Describe(ch chan<- *prometheus.Desc) { ch <- legacyDependentsDesc }

// Collect implements prometheus.Collector. A state that is not known is not
// reported as zero.
func (r *LegacyReporter) Collect(ch chan<- prometheus.Metric) {
	r.mu.Lock()
	state := r.state
	r.mu.Unlock()
	if state == nil {
		return
	}
	// Only agents move one by one; every other part is replaced at once.
	counts := map[pki.Role]int{pki.RoleAgent: 0}
	for _, dependent := range state.dependents {
		counts[dependent.role]++
	}
	for role, count := range counts {
		ch <- prometheus.MustNewConstMetric(legacyDependentsDesc, prometheus.GaugeValue, float64(count), string(role))
	}
}
