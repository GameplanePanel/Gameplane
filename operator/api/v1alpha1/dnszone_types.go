package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DNSZoneKind selects how Gameplane publishes into a DNSZone.
// +kubebuilder:validation:Enum=Provider;Hosted
type DNSZoneKind string

// DNSZoneKind values.
const (
	// DNSZoneKindProvider publishes into a zone hosted by an external DNS
	// provider through its API (credentials in a Secret).
	DNSZoneKindProvider DNSZoneKind = "Provider"
	// DNSZoneKindHosted serves the zone from a hidden primary run by Gameplane.
	DNSZoneKindHosted DNSZoneKind = "Hosted"
)

// DNSProvider names the external DNS provider adapter used by a Provider zone.
// +kubebuilder:validation:Enum=cloudflare;ovh;hetzner;rfc2136
type DNSProvider string

// DNSProvider values.
const (
	DNSProviderCloudflare DNSProvider = "cloudflare"
	DNSProviderOVH        DNSProvider = "ovh"
	DNSProviderHetzner    DNSProvider = "hetzner"
	DNSProviderRFC2136    DNSProvider = "rfc2136"
)

// DNSZoneState is the observed connection state of a DNSZone.
// +kubebuilder:validation:Enum=Connected;ManagerUnreachable;CredentialsRejected;ZoneNotFound;NoWritePermission;Pending
type DNSZoneState string

// DNSZoneState values.
const (
	DNSZoneStateConnected           DNSZoneState = "Connected"
	DNSZoneStateManagerUnreachable  DNSZoneState = "ManagerUnreachable"
	DNSZoneStateCredentialsRejected DNSZoneState = "CredentialsRejected"
	DNSZoneStateZoneNotFound        DNSZoneState = "ZoneNotFound"
	DNSZoneStateNoWritePermission   DNSZoneState = "NoWritePermission"
	DNSZoneStatePending             DNSZoneState = "Pending"
)

// DNSZoneSOA is the start-of-authority data of a hosted zone.
type DNSZoneSOA struct {
	// MName is the primary name server host name in the SOA record.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	MName string `json:"mname"`
	// RName is the responsible mailbox in DNS form (dots instead of @).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	RName string `json:"rname"`
	// Refresh is the SOA refresh interval in seconds.
	// +kubebuilder:validation:Minimum=1
	Refresh int32 `json:"refresh"`
	// Retry is the SOA retry interval in seconds.
	// +kubebuilder:validation:Minimum=1
	Retry int32 `json:"retry"`
	// Expire is the SOA expire interval in seconds.
	// +kubebuilder:validation:Minimum=1
	Expire int32 `json:"expire"`
	// Minimum is the SOA negative-caching TTL in seconds.
	// +kubebuilder:validation:Minimum=0
	Minimum int32 `json:"minimum"`
}

// DNSZoneSecondary is a secondary name server allowed to transfer a hosted zone.
type DNSZoneSecondary struct {
	// Address is the source CIDR the secondary transfers from.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	Address string `json:"address"`
	// TSIGSecretRef names a Secret holding the TSIG key (keys: name, algorithm, secret).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	TSIGSecretRef string `json:"tsigSecretRef"`
}

// DNSZoneHosted holds the settings of a Hosted zone.
type DNSZoneHosted struct {
	// SOA is the start-of-authority record of the zone.
	SOA DNSZoneSOA `json:"soa"`
	// Nameservers are the secondaries' host names, published as NS records.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=253
	Nameservers []string `json:"nameservers"`
	// Secondaries are the transfer clients allowed to pull the zone.
	// +kubebuilder:validation:MaxItems=16
	// +optional
	Secondaries []DNSZoneSecondary `json:"secondaries,omitempty"`
}

// DNSZoneSpec describes one zone Gameplane may publish into.
// +kubebuilder:validation:XValidation:rule="self.zone == oldSelf.zone",message="zone is immutable"
// +kubebuilder:validation:XValidation:rule="self.kind == oldSelf.kind",message="kind is immutable"
// +kubebuilder:validation:XValidation:rule="(self.kind == 'Hosted') == has(self.hosted)",message="hosted is required when kind is Hosted and forbidden otherwise"
// +kubebuilder:validation:XValidation:rule="self.kind != 'Provider' || (has(self.provider) && has(self.credentialsSecretRef) && size(self.credentialsSecretRef) > 0)",message="provider and credentialsSecretRef are required when kind is Provider"
// +kubebuilder:validation:XValidation:rule="self.kind != 'Hosted' || (!has(self.provider) && !has(self.credentialsSecretRef))",message="provider and credentialsSecretRef are forbidden when kind is Hosted"
type DNSZoneSpec struct {
	// Zone is the zone apex as an FQDN without a trailing dot.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)(\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)*$`
	Zone string `json:"zone"`

	// Kind is Provider (an external provider hosts the zone) or Hosted
	// (Gameplane serves it from a hidden primary). Immutable.
	// +kubebuilder:validation:Required
	Kind DNSZoneKind `json:"kind"`

	// Provider is the adapter used when Kind=Provider.
	// +optional
	Provider DNSProvider `json:"provider,omitempty"`

	// CredentialsSecretRef names a Secret in the release namespace labelled
	// gameplane.io/dns-credentials=<provider>. Used when Kind=Provider.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	CredentialsSecretRef string `json:"credentialsSecretRef,omitempty"`

	// DefaultTTL is the TTL in seconds for records that do not set one.
	// +kubebuilder:default=300
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=86400
	// +optional
	DefaultTTL int32 `json:"defaultTTL,omitempty"`

	// Paused stops every change to the zone while leaving its records in place.
	// +optional
	Paused bool `json:"paused,omitempty"`

	// Hosted holds the settings of a Hosted zone.
	// +optional
	Hosted *DNSZoneHosted `json:"hosted,omitempty"`
}

// DNSZoneJournalEntry records the record changes applied at one serial.
type DNSZoneJournalEntry struct {
	// Serial is the zone serial this change produced.
	Serial int64 `json:"serial"`
	// Added lists the records added at this serial.
	// +optional
	Added []DNSRecord `json:"added,omitempty"`
	// Removed lists the records removed at this serial.
	// +optional
	Removed []DNSRecord `json:"removed,omitempty"`
}

// DNSZoneStatus is the observed state of a DNSZone.
type DNSZoneStatus struct {
	// State is the connection state of the zone.
	// +optional
	State DNSZoneState `json:"state,omitempty"`
	// Message is a human-readable detail for State.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Message string `json:"message,omitempty"`
	// LastSyncTime is when the hub last reconciled the zone with its manager.
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`
	// OwnedRecords is the number of records Gameplane currently owns in the zone.
	// +optional
	OwnedRecords int32 `json:"ownedRecords,omitempty"`
	// Serial is the current zone serial (Hosted zones only).
	// +optional
	Serial int64 `json:"serial,omitempty"`
	// Journal holds the last 20 serial changes for IXFR (Hosted zones only).
	// +kubebuilder:validation:MaxItems=20
	// +optional
	Journal []DNSZoneJournalEntry `json:"journal,omitempty"`
	// Conditions carry structured state transitions.
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=dnsz
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Zone",type=string,JSONPath=`.spec.zone`
// +kubebuilder:printcolumn:name="Kind",type=string,JSONPath=`.spec.kind`
// +kubebuilder:printcolumn:name="Provider",type=string,JSONPath=`.spec.provider`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`
// +kubebuilder:rbac:groups=gameplane.local,resources=dnszones,verbs=get;list;watch

// DNSZone is a cluster-scoped zone Gameplane may publish DNS records into.
// The DNS hub reconciles it; the API creates it on behalf of an administrator.
type DNSZone struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec is required, so the immutable zone and kind always have an old
	// value to be compared with.
	// +kubebuilder:validation:Required
	Spec   DNSZoneSpec   `json:"spec"`
	Status DNSZoneStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// DNSZoneList is a list of DNSZones.
type DNSZoneList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DNSZone `json:"items"`
}

// init registers DNSZone types with the scheme builder.
func init() {
	SchemeBuilder.Register(&DNSZone{}, &DNSZoneList{})
}
