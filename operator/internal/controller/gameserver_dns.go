package controller

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// defaultDNSRecordTTL is the TTL, in seconds, of the records a game server publishes.
const defaultDNSRecordTTL int32 = 300

// maxDNSNameLength is the longest owner name a DNSRecord accepts.
const maxDNSNameLength = 253

// validSRVServiceName reports whether name is an RFC 6335 service name: 1 to 15
// lowercase letters, digits and hyphens, at least one letter, no hyphen at
// either end and no two hyphens in a row. The CRD pattern covers the character
// set and the ends; the letter and double-hyphen rules are checked here.
func validSRVServiceName(name string) bool {
	if name == "" || len(name) > 15 || strings.Contains(name, "--") ||
		strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		return false
	}
	letter := false
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z':
			letter = true
		case c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return letter
}

// dnsPortPublication is how one advertised template port can be reached from
// outside the cluster. ip or hostAddr is set when an address is known; port is
// the public port (0 when unknown); why explains the gap when nothing is published.
type dnsPortPublication struct {
	name string
	// ips holds the port's public IP addresses: at most one IPv4 and one
	// IPv6 address, so a dual-stack endpoint publishes both A and AAAA.
	ips      []string
	hostAddr string
	port     int32
	why      string
}

// desiredDNSRecords returns the records a game server publishes for its
// hostname (research.md R7 and R8). endpoints are the reconciled
// status.endpoints (tunnel endpoints first), svc the fronting Service (nil while
// it does not exist), and nodeIPs the external addresses of the node serving a
// NodePort or Hostport server (at most one IPv4 and one IPv6, empty when
// unknown). reason joins why some
// advertised ports or SRV entries are not published; it is empty when nothing
// was skipped.
func desiredDNSRecords(
	gs *gameplanev1alpha1.GameServer,
	tmpl *gameplanev1alpha1.GameTemplate,
	endpoints []gameplanev1alpha1.GameServerEndpoint,
	svc *corev1.Service,
	nodeIPs []string,
	hostname string,
	ttl int32,
) (records []gameplanev1alpha1.DNSRecord, reason string) {
	if hostname == "" || tmpl == nil {
		return nil, ""
	}
	var reasons []string
	addReason := func(r string) {
		if r == "" {
			return
		}
		for _, existing := range reasons {
			if existing == r {
				return
			}
		}
		reasons = append(reasons, r)
	}

	pubs := make(map[string]dnsPortPublication)
	protocols := make(map[string]corev1.Protocol)
	var order []string
	for _, p := range tmpl.Spec.Ports {
		if !p.Advertise {
			continue
		}
		order = append(order, p.Name)
		protocols[p.Name] = p.Protocol
		pub := resolveDNSPortPublication(gs, p, endpoints, svc, nodeIPs)
		pub.ips = canonicalDNSAddresses(pub.ips)
		pubs[p.Name] = pub
		if len(pub.ips) == 0 && pub.hostAddr == "" {
			addReason(pub.why)
		}
	}

	// The A and AAAA records follow the first port that resolves to an IP
	// address: A for its IPv4 address, AAAA for its IPv6 address, both when
	// the endpoint is dual-stack (spec.md edge cases).
	var primary []string
	for _, name := range order {
		if ips := pubs[name].ips; len(ips) > 0 {
			primary = ips
			break
		}
	}
	for _, family := range []gameplanev1alpha1.DNSRecordType{gameplanev1alpha1.DNSRecordTypeA, gameplanev1alpha1.DNSRecordTypeAAAA} {
		for _, ip := range primary {
			if dnsAddressRecordType(ip) != family {
				continue
			}
			records = append(records, gameplanev1alpha1.DNSRecord{
				Name:   hostname,
				Type:   family,
				TTL:    ttl,
				Values: []string{ip},
			})
		}
	}

	for _, srv := range tmpl.Spec.SRV {
		if !validSRVServiceName(srv.Service) {
			addReason(fmt.Sprintf("Not published: SRV service name %q is not valid", srv.Service))
			continue
		}
		pub, ok := pubs[srv.Port]
		if !ok {
			addReason(fmt.Sprintf("Not published: SRV %s names no advertised port", srv.Service))
			continue
		}
		if !strings.EqualFold(srv.Protocol, string(cmp.Or(protocols[srv.Port], corev1.ProtocolTCP))) {
			addReason(fmt.Sprintf("Not published: SRV %s is %s but port %s is not", srv.Service, srv.Protocol, srv.Port))
			continue
		}
		owner := fmt.Sprintf("_%s._%s.%s", srv.Service, srv.Protocol, hostname)
		if len(owner) > maxDNSNameLength {
			addReason(fmt.Sprintf("Not published: SRV %s name is longer than %d characters", srv.Service, maxDNSNameLength))
			continue
		}
		if len(pub.ips) == 0 && pub.hostAddr == "" {
			// The port has no address; its reason was reported above.
			addReason(pub.why)
			continue
		}
		if pub.port == 0 {
			addReason("Not published: public port unknown")
			continue
		}
		// The SRV target is the server hostname, so the port must sit on the
		// addresses that hostname resolves to: the primary IPs, or the ingress
		// hostname the admin pointed the server hostname at.
		switch {
		case len(pub.ips) > 0 && slices.Equal(pub.ips, primary):
		case len(pub.ips) == 0 && pub.hostAddr != "" && pub.hostAddr == hostname:
		default:
			if len(pub.ips) == 0 {
				addReason(cmp.Or(pub.why, "Not published: address is a hostname"))
			} else {
				addReason(fmt.Sprintf("Not published: %s address differs from %s", pub.name, hostname))
			}
			continue
		}
		records = append(records, gameplanev1alpha1.DNSRecord{
			Name: owner,
			Type: gameplanev1alpha1.DNSRecordTypeSRV,
			TTL:  ttl,
			Values: []string{fmt.Sprintf("%d %d %d %s.",
				srv.Priority, srv.Weight, pub.port, hostname)},
		})
	}

	return records, strings.Join(reasons, "; ")
}

// resolveDNSPortPublication picks the public address and port for one
// advertised template port. Precedence: explicit publicMappings, then a
// non-private tunnel endpoint, then the exposure mode of the fronting Service.
func resolveDNSPortPublication(
	gs *gameplanev1alpha1.GameServer,
	p gameplanev1alpha1.GamePort,
	endpoints []gameplanev1alpha1.GameServerEndpoint,
	svc *corev1.Service,
	nodeIPs []string,
) dnsPortPublication {
	pub := dnsPortPublication{name: p.Name}

	if gs.Spec.Networking.DNS != nil {
		for _, m := range gs.Spec.Networking.DNS.PublicMappings {
			if m.Port != p.Name {
				continue
			}
			pub.port = m.PublicPort
			if net.ParseIP(m.Address) != nil {
				pub.ips = []string{m.Address}
			} else {
				pub.hostAddr = m.Address
			}
			return pub
		}
	}

	for _, ep := range endpoints {
		if ep.Name != p.Name || ep.TunnelProvider == "" || ep.Private {
			continue
		}
		if net.ParseIP(ep.Host) == nil {
			pub.why = "Not published: tunnel address is a hostname"
			return pub
		}
		pub.ips = []string{ep.Host}
		pub.port = ep.Port
		return pub
	}

	if gs.Spec.Networking.Expose == "Hostport" {
		if len(nodeIPs) == 0 {
			pub.why = "Not published: node address unknown"
			return pub
		}
		// The pod binds hostPort = containerPort for advertised ports, so the
		// container port is the public port in this mode.
		pub.ips = nodeIPs
		pub.port = p.ContainerPort
		return pub
	}

	if svc == nil {
		pub.why = "Not published: service not ready"
		return pub
	}
	var servicePort *corev1.ServicePort
	for i := range svc.Spec.Ports {
		if svc.Spec.Ports[i].Name == p.Name {
			servicePort = &svc.Spec.Ports[i]
			break
		}
	}

	switch svc.Spec.Type {
	case corev1.ServiceTypeLoadBalancer:
		var lbIPs []string
		for _, ing := range svc.Status.LoadBalancer.Ingress {
			lbIPs = append(lbIPs, ing.IP)
		}
		pub.ips = dnsFamilyAddresses(lbIPs)
		if len(pub.ips) == 0 {
			for _, ing := range svc.Status.LoadBalancer.Ingress {
				if ing.Hostname != "" {
					pub.hostAddr = ing.Hostname
					break
				}
			}
		}
		if len(pub.ips) == 0 && pub.hostAddr == "" {
			pub.why = "Not published: load balancer has no address"
			return pub
		}
		if len(pub.ips) == 0 {
			pub.why = "Not published: address is a hostname"
		}
		if servicePort != nil {
			pub.port = servicePort.Port
		}
	case corev1.ServiceTypeNodePort:
		if len(nodeIPs) == 0 {
			pub.why = "Not published: node address unknown"
			return pub
		}
		pub.ips = nodeIPs
		if servicePort != nil {
			pub.port = servicePort.NodePort
		}
	default:
		pub.why = "Not published: not reachable from outside"
		return pub
	}
	return pub
}

// canonicalDNSAddresses returns ips in their one canonical spelling. An address
// typed by hand can be written in several ways: "::ffff:192.0.2.1" is the IPv4
// address 192.0.2.1 but not a valid A record value, and an IPv6 address with
// leading zeros never equals the value a DNS provider returns for it.
func canonicalDNSAddresses(ips []string) []string {
	var out []string
	for _, ip := range ips {
		if parsed := net.ParseIP(ip); parsed != nil {
			out = append(out, parsed.String())
		}
	}
	return out
}

// dnsAddressRecordType returns the address record type for an IP: A for
// IPv4, AAAA for IPv6, "" when ip is not an IP address.
func dnsAddressRecordType(ip string) gameplanev1alpha1.DNSRecordType {
	parsed := net.ParseIP(ip)
	switch {
	case parsed == nil:
		return ""
	case parsed.To4() != nil:
		return gameplanev1alpha1.DNSRecordTypeA
	default:
		return gameplanev1alpha1.DNSRecordTypeAAAA
	}
}

// dnsFamilyAddresses keeps the first IPv4 and the first IPv6 address of ips,
// in their original order, and drops anything that is not an IP address.
func dnsFamilyAddresses(ips []string) []string {
	var out []string
	var haveV4, haveV6 bool
	for _, ip := range ips {
		switch dnsAddressRecordType(ip) {
		case gameplanev1alpha1.DNSRecordTypeA:
			if !haveV4 {
				haveV4 = true
				out = append(out, ip)
			}
		case gameplanev1alpha1.DNSRecordTypeAAAA:
			if !haveV6 {
				haveV6 = true
				out = append(out, ip)
			}
		}
	}
	return out
}

// dnsNodeAddresses returns the external addresses of the node that serves a
// NodePort or Hostport server (at most one IPv4 and one IPv6), or nil when
// they are not known or not applicable.
func (r *GameServerReconciler) dnsNodeAddresses(ctx context.Context, gs *gameplanev1alpha1.GameServer, svc *corev1.Service) ([]string, error) {
	if gs.Spec.Networking.Expose == "Hostport" {
		node, err := r.hostportEndpointNode(ctx, gs)
		if err != nil || node == nil {
			return nil, err
		}
		return nodeExternalIPs(node, nil), nil
	}
	if svc != nil && svc.Spec.Type == corev1.ServiceTypeNodePort {
		return r.nodePortExternalIPs(ctx, gs, svc)
	}
	return nil, nil
}

// reconcileDNSRecordSet keeps the DNSRecordSet of a game server in step with
// its publishable records, mirrors the hub's per-record status into
// gs.Status.DNS, and sets the DNSPublished condition. The caller patches gs.
func (r *GameServerReconciler) reconcileDNSRecordSet(
	ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate, svc *corev1.Service,
) error {
	if !r.Addons.dnsInstalled() {
		// A server reconciled while DNS was on keeps its status.dns and
		// DNSPublished condition after the DNS add-on is removed; nothing
		// publishes any more, so both are cleared (status.dns stays empty without DNS).
		gs.Status.DNS = nil
		gs.Status.Conditions = removeCondition(gs.Status.Conditions, gameplanev1alpha1.GameServerConditionDNSPublished)
		return nil
	}

	hostname := cmp.Or(gs.Spec.Networking.Hostname, r.TemplateHostnames[gs.Spec.TemplateRef.Name])
	publish := gs.Spec.Networking.DNS == nil || gs.Spec.Networking.DNS.Publish == nil || *gs.Spec.Networking.DNS.Publish

	var records []gameplanev1alpha1.DNSRecord
	var reason string
	if hostname != "" && publish {
		nodeIPs, err := r.dnsNodeAddresses(ctx, gs, svc)
		if err != nil {
			return fmt.Errorf("resolve DNS node address: %w", err)
		}
		records, reason = desiredDNSRecords(gs, tmpl, gs.Status.Endpoints, svc, nodeIPs, hostname, defaultDNSRecordTTL)
	}

	if len(records) == 0 {
		if err := r.deleteDNSRecordSet(ctx, gs); err != nil {
			return err
		}
		if reason == "" {
			gs.Status.DNS = nil
		} else {
			gs.Status.DNS = &gameplanev1alpha1.GameServerDNSStatus{Reason: reason}
		}
		gs.Status.Conditions = removeCondition(gs.Status.Conditions, gameplanev1alpha1.GameServerConditionDNSPublished)
		return nil
	}

	desired := gameplanev1alpha1.DNSRecordSetSpec{
		Owner:   gameplanev1alpha1.DNSRecordOwner{Kind: gameplanev1alpha1.DNSRecordOwnerGameServer, Name: gs.Name},
		Records: records,
	}

	var rs gameplanev1alpha1.DNSRecordSet
	err := r.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name}, &rs)
	switch {
	case apierrors.IsNotFound(err):
		rs = gameplanev1alpha1.DNSRecordSet{
			ObjectMeta: metav1.ObjectMeta{Name: gs.Name, Namespace: gs.Namespace},
			Spec:       desired,
		}
		if err := ctrl.SetControllerReference(gs, &rs, r.Scheme); err != nil {
			return fmt.Errorf("set DNSRecordSet owner: %w", err)
		}
		if err := r.Create(ctx, &rs); err != nil {
			return fmt.Errorf("create DNSRecordSet %s: %w", gs.Name, err)
		}
	case err != nil:
		return fmt.Errorf("get DNSRecordSet %s: %w", gs.Name, err)
	case rs.DeletionTimestamp != nil || !hasSoleController(&rs, gs, "GameServer"):
		// A record set with this server's name that this server does not
		// control belongs to someone else: leave it alone and say so.
		gs.Status.DNS = &gameplanev1alpha1.GameServerDNSStatus{Reason: dnsRecordSetCollisionReason}
		gs.Status.Conditions = upsertCondition(gs.Status.Conditions, metav1.Condition{
			Type:               gameplanev1alpha1.GameServerConditionDNSPublished,
			Status:             metav1.ConditionFalse,
			Reason:             "NotPublished",
			Message:            "A DNS record for this server could not be published.",
			ObservedGeneration: gs.Generation,
			LastTransitionTime: metav1.Now(),
		})
		return nil
	default:
		if !equality.Semantic.DeepEqual(rs.Spec, desired) {
			rs.Spec = desired
			if err := r.Update(ctx, &rs); err != nil {
				return fmt.Errorf("update DNSRecordSet %s: %w", gs.Name, err)
			}
		}
	}

	observed := observedDNSRecords(records, &rs)
	gs.Status.DNS = &gameplanev1alpha1.GameServerDNSStatus{Reason: reason, Records: observed}
	gs.Status.Conditions = upsertCondition(gs.Status.Conditions, dnsPublishedCondition(gs, records, observed))
	return nil
}

// dnsRecordSetCollisionReason is shown when a DNSRecordSet with the server's
// name exists and is not controlled by the server.
const dnsRecordSetCollisionReason = "Not published: a DNS record set with this server's name belongs to something else"

// observedDNSRecords returns the hub's per-record status for the desired
// records, keeping only what describes them as they are now. A status for a
// record that is no longer desired is dropped. A Published or Present status
// counts only when the hub has seen the current spec and the values in the zone
// are the desired ones; otherwise the record is reported Pending, so a status
// written for older values never reads as published.
func observedDNSRecords(desired []gameplanev1alpha1.DNSRecord, rs *gameplanev1alpha1.DNSRecordSet) []gameplanev1alpha1.DNSRecordStatus {
	current := rs.Status.ObservedGeneration == rs.Generation
	var out []gameplanev1alpha1.DNSRecordStatus
	for _, want := range desired {
		for _, got := range rs.Status.Records {
			if got.Name != want.Name || got.Type != want.Type {
				continue
			}
			published := got.State == gameplanev1alpha1.DNSRecordStatePublished || got.State == gameplanev1alpha1.DNSRecordStatePresent
			switch {
			case published && (!current || !sameDNSValues(got.AppliedValues, want.Values)):
				got.State = gameplanev1alpha1.DNSRecordStatePending
				got.Reason = ""
			case !published && !current:
				got.State = gameplanev1alpha1.DNSRecordStatePending
				got.Reason = ""
			}
			out = append(out, got)
			break
		}
	}
	return out
}

// sameDNSValues reports whether two value lists hold the same values, in any order.
func sameDNSValues(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	as, bs := slices.Clone(a), slices.Clone(b)
	slices.Sort(as)
	slices.Sort(bs)
	return slices.Equal(as, bs)
}

// dnsPublishedCondition derives the DNSPublished condition from the desired
// records and the hub's status for them.
func dnsPublishedCondition(
	gs *gameplanev1alpha1.GameServer, desired []gameplanev1alpha1.DNSRecord, observed []gameplanev1alpha1.DNSRecordStatus,
) metav1.Condition {
	ready, notPublished := true, false
	for _, want := range desired {
		var found *gameplanev1alpha1.DNSRecordStatus
		for i := range observed {
			if observed[i].Name == want.Name && observed[i].Type == want.Type {
				found = &observed[i]
				break
			}
		}
		if found == nil {
			ready = false
			continue
		}
		switch found.State {
		case gameplanev1alpha1.DNSRecordStatePublished, gameplanev1alpha1.DNSRecordStatePresent:
		case gameplanev1alpha1.DNSRecordStateNotPublished:
			ready = false
			notPublished = true
		default:
			ready = false
		}
	}
	cond := metav1.Condition{
		Type:               gameplanev1alpha1.GameServerConditionDNSPublished,
		ObservedGeneration: gs.Generation,
		LastTransitionTime: metav1.Now(),
	}
	switch {
	case ready:
		cond.Status = metav1.ConditionTrue
		cond.Reason = "Published"
		cond.Message = "All DNS records for this server are published."
	case notPublished:
		cond.Status = metav1.ConditionFalse
		cond.Reason = "NotPublished"
		cond.Message = "A DNS record for this server could not be published."
	default:
		cond.Status = metav1.ConditionFalse
		cond.Reason = "Pending"
		cond.Message = "DNS records for this server are waiting to be published."
	}
	return cond
}

// deleteDNSRecordSet removes the game server's DNSRecordSet when one exists
// and the server controls it.
func (r *GameServerReconciler) deleteDNSRecordSet(ctx context.Context, gs *gameplanev1alpha1.GameServer) error {
	var rs gameplanev1alpha1.DNSRecordSet
	if err := r.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name}, &rs); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get DNSRecordSet %s: %w", gs.Name, err)
	}
	if !hasSoleController(&rs, gs, "GameServer") {
		// Not this server's record set: never delete it.
		return nil
	}
	if err := r.Delete(ctx, &rs, client.Preconditions{UID: &rs.UID, ResourceVersion: &rs.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete DNSRecordSet %s: %w", gs.Name, err)
	}
	return nil
}
