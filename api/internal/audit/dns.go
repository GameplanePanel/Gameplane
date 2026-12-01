package audit

// DNS zone and record audit event names (spec 046, FR-025). The audit table has
// no event column: handlers pass one of these names as the first word of the
// request's audit target, built with DNSTarget.
const (
	// EventDNSZoneCreate is recorded when an admin adds a DNS zone.
	EventDNSZoneCreate = "dns_zone.create"
	// EventDNSZoneUpdate is recorded when an admin edits a DNS zone.
	EventDNSZoneUpdate = "dns_zone.update"
	// EventDNSZoneDelete is recorded when an admin deletes a DNS zone.
	EventDNSZoneDelete = "dns_zone.delete"
	// EventDNSZoneTest is recorded when an admin requests a connection check.
	EventDNSZoneTest = "dns_zone.test"
	// EventDNSZoneImport is recorded when an admin imports a zone file.
	EventDNSZoneImport = "dns_zone.import"
	// EventDNSRecordCreate is recorded when an admin adds a hosted record.
	EventDNSRecordCreate = "dns_record.create"
	// EventDNSRecordUpdate is recorded when an admin edits a hosted record.
	EventDNSRecordUpdate = "dns_record.update"
	// EventDNSRecordDelete is recorded when an admin deletes a hosted record.
	EventDNSRecordDelete = "dns_record.delete"
)

// DNSTarget builds the audit target string for a DNS event. It uses the same
// key=value encoding as ThemeTarget. Callers must pass only names, kinds,
// counts and flags. Never pass credential values, TSIG secrets or request bodies.
func DNSTarget(event string, kv ...string) string {
	return ThemeTarget(event, kv...)
}
