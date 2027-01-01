// DNS zone model (spec 046): validation of zone create and patch bodies, the
// provider credentials Secrets, and the zone response view. The HTTP handlers
// live in dns_zones.go and dns_zones_write.go.

package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// dnsZoneRE matches a zone apex as an FQDN without a trailing dot (CRD pattern).
var dnsZoneRE = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)(\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)*$`)

// dnsCredentialKeys lists the exact credential keys per provider (contracts/crds.md).
var dnsCredentialKeys = map[string][]string{
	"cloudflare": {"apiToken"},
	"hetzner":    {"apiToken"},
	"ovh":        {"endpoint", "applicationKey", "applicationSecret", "consumerKey"},
	"rfc2136":    {"server", "tsigName", "tsigAlgorithm", "tsigSecret"},
}

// normalizeDNSZone lower-cases a zone, drops a trailing dot and checks the form.
func normalizeDNSZone(raw string) (string, error) {
	zone := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if len(zone) > 253 || !dnsZoneRE.MatchString(zone) {
		return "", errors.New("zone must be a DNS name such as example.com")
	}
	return zone, nil
}

// dnsObjectName is the DNSZone object name of a zone: its DNS-label form
// (example.com becomes example-com). Zones whose label form exceeds 63
// characters are refused (open question 3).
func dnsObjectName(zone string) (string, error) {
	name := strings.ReplaceAll(zone, ".", "-")
	if len(name) > 63 || !dnsLabelRE.MatchString(name) {
		return "", errors.New("zone has no DNS-label object name of 63 characters or fewer")
	}
	return name, nil
}

// dnsSecretName is the provider credentials Secret name of a zone object (contracts example dns-example-com).
func dnsSecretName(objName string) string {
	return "dns-" + objName
}

// checkDNSCredentials requires exactly the provider's keys, each non-empty.
// Errors name a key and never carry a value.
func checkDNSCredentials(provider string, creds map[string]string) error {
	keys, ok := dnsCredentialKeys[provider]
	if !ok {
		return errors.New("provider must be one of cloudflare, ovh, hetzner, rfc2136")
	}
	for _, key := range keys {
		if strings.TrimSpace(creds[key]) == "" {
			return fmt.Errorf("credentials must include a non-empty %s", key)
		}
	}
	unknown := make([]string, 0)
	for key := range creds {
		if !slices.Contains(keys, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("credentials has unknown key %s", unknown[0])
	}
	return nil
}

// validateDNSHosted checks a hosted block against the CRD limits.
func validateDNSHosted(h dnsHostedBody) error {
	if h.SOA.MName == "" || len(h.SOA.MName) > 253 || h.SOA.RName == "" || len(h.SOA.RName) > 253 {
		return errors.New("soa mname and rname are required and at most 253 characters")
	}
	if h.SOA.Refresh < 1 || h.SOA.Retry < 1 || h.SOA.Expire < 1 || h.SOA.Minimum < 0 {
		return errors.New("soa refresh, retry and expire must be at least 1 and minimum at least 0")
	}
	if len(h.Nameservers) < 1 || len(h.Nameservers) > dnsMaxNameservers {
		return fmt.Errorf("nameservers must hold between 1 and %d entries", dnsMaxNameservers)
	}
	for _, ns := range h.Nameservers {
		// The hub publishes these as the apex NS records: each must be a host name.
		if ns == "" || len(ns) > 253 || !validDNSHostName(ns) {
			return errors.New("each nameserver must be a non-empty host name of at most 253 characters")
		}
	}
	if len(h.Secondaries) > dnsMaxSecondaries {
		return fmt.Errorf("secondaries must hold at most %d entries", dnsMaxSecondaries)
	}
	for _, s := range h.Secondaries {
		if s.Address == "" || len(s.Address) > 64 {
			return errors.New("each secondary needs an address of at most 64 characters")
		}
		if s.TSIGSecretRef == "" || len(s.TSIGSecretRef) > 253 {
			return errors.New("each secondary needs a tsigSecretRef of at most 253 characters")
		}
	}
	return nil
}

// dnsTTLOrDefault applies the default TTL to an omitted value and checks the CRD range.
func dnsTTLOrDefault(ttl int64) (int64, error) {
	if ttl == 0 {
		return dnsDefaultTTL, nil
	}
	if ttl < dnsMinTTL || ttl > dnsMaxTTL {
		return 0, invalidDNS("server.dns.zone_invalid", "defaultTTL must be between 60 and 86400 seconds")
	}
	return ttl, nil
}

// dnsZonePlan is a validated zone create, before any cluster is touched.
type dnsZonePlan struct {
	zone       string
	objName    string
	kind       string
	provider   string
	secretName string
	secretData map[string][]byte
	spec       map[string]any
}

// planDNSZone validates a create body and builds the DNSZone spec.
func planDNSZone(body dnsZoneCreateBody) (dnsZonePlan, error) {
	var plan dnsZonePlan
	zone, err := normalizeDNSZone(body.Zone)
	if err != nil {
		return plan, invalidDNS("server.dns.zone_invalid", err.Error())
	}
	objName, err := dnsObjectName(zone)
	if err != nil {
		return plan, invalidDNS("server.dns.zone_invalid", err.Error())
	}
	ttl, err := dnsTTLOrDefault(body.DefaultTTL)
	if err != nil {
		return plan, err
	}
	plan.zone = zone
	plan.objName = objName
	plan.kind = body.Kind
	switch body.Kind {
	case dnsKindProvider:
		if body.Hosted != nil {
			return plan, invalidDNS("server.dns.zone_invalid", "hosted applies to Hosted zones only")
		}
		if _, known := dnsCredentialKeys[body.Provider]; !known {
			return plan, invalidDNS("server.dns.zone_invalid", "provider must be one of cloudflare, ovh, hetzner, rfc2136")
		}
		if err := checkDNSCredentials(body.Provider, body.Credentials); err != nil {
			return plan, invalidDNS("server.dns.credentials_invalid", err.Error())
		}
		plan.provider = body.Provider
		plan.secretName = dnsSecretName(objName)
		plan.secretData = make(map[string][]byte, len(body.Credentials))
		for key, value := range body.Credentials {
			plan.secretData[key] = []byte(value)
		}
		plan.spec = map[string]any{
			"zone":                 zone,
			"kind":                 dnsKindProvider,
			"provider":             body.Provider,
			"credentialsSecretRef": plan.secretName,
			"defaultTTL":           ttl,
		}
	case dnsKindHosted:
		if body.Provider != "" || len(body.Credentials) > 0 {
			return plan, invalidDNS("server.dns.zone_invalid", "provider and credentials apply to Provider zones only")
		}
		if body.Hosted == nil {
			return plan, invalidDNS("server.dns.zone_invalid", "hosted is required for a Hosted zone")
		}
		if err := validateDNSHosted(*body.Hosted); err != nil {
			return plan, invalidDNS("server.dns.zone_invalid", err.Error())
		}
		hosted, err := runtime.DefaultUnstructuredConverter.ToUnstructured(body.Hosted)
		if err != nil {
			return plan, fmt.Errorf("encode hosted: %w", err)
		}
		plan.spec = map[string]any{
			"zone":       zone,
			"kind":       dnsKindHosted,
			"defaultTTL": ttl,
			"hosted":     hosted,
		}
	default:
		return plan, invalidDNS("server.dns.zone_invalid", "kind must be Provider or Hosted")
	}
	return plan, nil
}

// zoneObject builds the unstructured DNSZone for a plan. A Provider zone gets
// dnsDeleteCredentialsAnnotation, because the API creates its credentials
// Secret for that zone alone: once the zone is removed, the provider manager
// deletes the Secret at the DNS hub's request, so reconnecting starts clean.
func (p dnsZonePlan) zoneObject() *unstructured.Unstructured {
	meta := map[string]any{"name": p.objName}
	if p.secretName != "" {
		meta["annotations"] = map[string]any{dnsDeleteCredentialsAnnotation: "true"}
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "DNSZone",
		"metadata":   meta,
		"spec":       p.spec,
	}}
}

// zoneSpecString reads a string field of the zone spec.
func zoneSpecString(obj *unstructured.Unstructured, field string) string {
	v, _, _ := unstructured.NestedString(obj.Object, "spec", field)
	return v
}

// zoneKind returns the zone's kind and zone name.
func zoneKind(obj *unstructured.Unstructured) (zone string, kind string) {
	return zoneSpecString(obj, "zone"), zoneSpecString(obj, "kind")
}

// zoneDefaultTTL returns the zone's default TTL (the CRD default is 300).
func zoneDefaultTTL(obj *unstructured.Unstructured) int64 {
	ttl, _, _ := unstructured.NestedInt64(obj.Object, "spec", "defaultTTL")
	if ttl == 0 {
		return dnsDefaultTTL
	}
	return ttl
}

// hostedOf reads spec.hosted of a zone, or nil.
func hostedOf(obj *unstructured.Unstructured) *dnsHostedBody {
	raw, found, err := unstructured.NestedMap(obj.Object, "spec", "hosted")
	if err != nil || !found {
		return nil
	}
	var h dnsHostedBody
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &h); err != nil {
		return nil
	}
	return &h
}

// providerCredentialsReady reports whether the provider Secret exists and holds every required key.
func (t dnsTarget) providerCredentialsReady(ctx context.Context, obj *unstructured.Unstructured) bool {
	provider := zoneSpecString(obj, "provider")
	secretName := zoneSpecString(obj, "credentialsSecretRef")
	if provider == "" || secretName == "" {
		return false
	}
	sec, err := t.client.Secrets(t.forProvider(provider).secretNS).Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		if !apierrors.IsNotFound(err) {
			slog.Warn("dns credentials secret unreadable", "cluster", t.id, "secret", secretName, "err", err)
		}
		return false
	}
	for _, key := range dnsCredentialKeys[provider] {
		if len(sec.Data[key]) == 0 {
			return false
		}
	}
	return true
}

// tsigReady reports whether a hosted zone has secondaries and every TSIG Secret they name exists.
func (t dnsTarget) tsigReady(ctx context.Context, h *dnsHostedBody) bool {
	if h == nil || len(h.Secondaries) == 0 {
		return false
	}
	for _, s := range h.Secondaries {
		if _, err := t.client.Secrets(t.secretNS).Get(ctx, s.TSIGSecretRef, metav1.GetOptions{}); err != nil {
			return false
		}
	}
	return true
}

// zoneView builds the response view of a DNSZone.
func (t dnsTarget) zoneView(ctx context.Context, obj *unstructured.Unstructured) dnsZoneView {
	zone, kind := zoneKind(obj)
	view := dnsZoneView{
		Name:       obj.GetName(),
		Zone:       zone,
		Kind:       kind,
		Provider:   zoneSpecString(obj, "provider"),
		State:      dnsStatePending,
		DefaultTTL: zoneDefaultTTL(obj),
		Cluster:    t.id,
	}
	if state := statusString(obj, "state"); state != "" {
		view.State = state
	}
	view.Message = statusString(obj, "message")
	if ts := statusString(obj, "lastSyncTime"); ts != "" {
		view.LastSyncTime = &ts
	}
	view.OwnedRecords, _, _ = unstructured.NestedInt64(obj.Object, "status", "ownedRecords")
	view.Serial, _, _ = unstructured.NestedInt64(obj.Object, "status", "serial")
	view.Paused, _, _ = unstructured.NestedBool(obj.Object, "spec", "paused")
	if kind == dnsKindHosted {
		view.Hosted = hostedOf(obj)
		view.CredentialsSet = t.tsigReady(ctx, view.Hosted)
	} else {
		view.CredentialsSet = t.providerCredentialsReady(ctx, obj)
	}
	return view
}

// statusString reads a string field of the zone status.
func statusString(obj *unstructured.Unstructured, field string) string {
	v, _, _ := unstructured.NestedString(obj.Object, "status", field)
	return v
}

// putDNSCredentials creates or replaces a labelled credentials Secret. It replaces
// the whole data map, never merges, so a rotated key set cannot leave old keys behind.
// Only a Secret that Gameplane created (managed-by plus the credentials label) is
// replaced. created reports whether this call created it.
func putDNSCredentials(ctx context.Context, t dnsTarget, name, provider string, data map[string][]byte) (created bool, err error) {
	labels := map[string]string{dnsProviderLabel: provider, ManagedByLabel: managedByValue}
	secrets := t.client.Secrets(t.secretNS)
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: t.secretNS, Labels: labels},
		Type:       corev1.SecretTypeOpaque,
		Data:       data,
	}
	_, err = secrets.Create(ctx, desired, metav1.CreateOptions{})
	if err == nil {
		return true, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return false, err
	}
	existing, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return false, err
	}
	if !managedDNSSecret(existing) {
		return false, messages.New("server.dns.secret_not_managed", nil)
	}
	existing.Labels[dnsProviderLabel] = provider
	existing.Labels[ManagedByLabel] = managedByValue
	existing.Data = data
	existing.StringData = nil
	_, err = secrets.Update(ctx, existing, metav1.UpdateOptions{})
	return false, err
}

// managedDNSSecret reports whether Gameplane made a credentials Secret
// (managed-by plus the credentials label), so a PATCH may replace it.
func managedDNSSecret(sec *corev1.Secret) bool {
	return sec.Labels[ManagedByLabel] == managedByValue && sec.Labels[dnsProviderLabel] != ""
}

// checkDNSCredentialsWritable refuses, before any write, a credentials change
// whose Secret exists but is not managed by Gameplane. A missing Secret is
// writable: putDNSCredentials creates it.
func checkDNSCredentialsWritable(ctx context.Context, t dnsTarget, name string) error {
	sec, err := t.client.Secrets(t.secretNS).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read credentials secret %s: %w", name, err)
	}
	if !managedDNSSecret(sec) {
		return messages.New("server.dns.secret_not_managed", nil)
	}
	return nil
}

// createDNSCredentials creates a labelled credentials Secret for a zone create. It
// never overwrites: a Secret that already exists is an AlreadyExists error, so a
// create cannot replace credentials it did not write.
func createDNSCredentials(ctx context.Context, t dnsTarget, name, provider string, data map[string][]byte) error {
	_, err := createDNSCredentialsUID(ctx, t, name, provider, data)
	return err
}

// createDNSCredentialsUID is createDNSCredentials that also returns the new
// Secret's UID, which binds a rollback delete to this Secret.
func createDNSCredentialsUID(ctx context.Context, t dnsTarget, name, provider string, data map[string][]byte) (types.UID, error) {
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: t.secretNS,
			Labels:    map[string]string{dnsProviderLabel: provider, ManagedByLabel: managedByValue},
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}
	made, err := t.client.Secrets(t.secretNS).Create(ctx, desired, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("create credentials secret %s: %w", name, err)
	}
	return made.GetUID(), nil
}

// preflightDNSSecret refuses a zone create whose credentials Secret name is already
// taken, whether or not Gameplane made it: a create never overwrites a Secret
// (OD-9 row 5). The 409 names the Secret, because no zone of that name exists.
func preflightDNSSecret(ctx context.Context, t dnsTarget, name string) error {
	_, err := t.client.Secrets(t.secretNS).Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		return credentialsSecretExists(t, name)
	}
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// credentialsSecretExists is the 409 for a credentials Secret name that is already taken.
func credentialsSecretExists(t dnsTarget, name string) error {
	return messages.New("server.dns.credentials_secret_exists", map[string]any{"secret": name, "namespace": t.secretNS})
}
