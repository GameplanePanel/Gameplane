package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DNSWithdrawFinalizer is set by the DNS hub on a DNSRecordSet so that its
// records are withdrawn from the provider before the object disappears.
const DNSWithdrawFinalizer = "gameplane.local/dns-withdraw"

// DNSRecordType is the resource record type of a DNSRecord.
// +kubebuilder:validation:Enum=A;AAAA;CNAME;MX;TXT;SRV;CAA;NS
type DNSRecordType string

// DNSRecordType values.
const (
	DNSRecordTypeA     DNSRecordType = "A"
	DNSRecordTypeAAAA  DNSRecordType = "AAAA"
	DNSRecordTypeCNAME DNSRecordType = "CNAME"
	DNSRecordTypeMX    DNSRecordType = "MX"
	DNSRecordTypeTXT   DNSRecordType = "TXT"
	DNSRecordTypeSRV   DNSRecordType = "SRV"
	DNSRecordTypeCAA   DNSRecordType = "CAA"
	DNSRecordTypeNS    DNSRecordType = "NS"
)

// DNSRecordState is the publication state of one record in a DNSRecordSet.
// +kubebuilder:validation:Enum=Published;Present;Pending;NotPublished
type DNSRecordState string

// DNSRecordState values.
const (
	// DNSRecordStatePublished means the record was written to the zone by Gameplane.
	DNSRecordStatePublished DNSRecordState = "Published"
	// DNSRecordStatePresent means an unowned record already matches the desired values.
	DNSRecordStatePresent DNSRecordState = "Present"
	// DNSRecordStatePending means the record is queued and not yet applied.
	DNSRecordStatePending DNSRecordState = "Pending"
	// DNSRecordStateNotPublished means the record cannot be published (conflict, no zone, unknown port or address).
	DNSRecordStateNotPublished DNSRecordState = "NotPublished"
)

// DNSRecord is one resource record set: a name, a type, a TTL and its values.
type DNSRecord struct {
	// Name is the owner name as an FQDN without a trailing dot. A leading
	// underscore label (for example _minecraft._tcp.play.example.com) is allowed.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^(_?[a-z0-9]([-a-z0-9_]{0,61}[a-z0-9])?)(\.[a-z0-9_]([-a-z0-9_]{0,61}[a-z0-9])?)*$`
	Name string `json:"name"`

	// Type is the record type.
	// +kubebuilder:validation:Required
	Type DNSRecordType `json:"type"`

	// TTL is the time to live in seconds.
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=86400
	TTL int32 `json:"ttl"`

	// Values are the record data. SRV values are "priority weight port target".
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=1024
	Values []string `json:"values"`
}

// DNSRecordOwnerKind identifies what owns a DNSRecordSet.
// +kubebuilder:validation:Enum=GameServer;Admin
type DNSRecordOwnerKind string

// DNSRecordOwnerKind values.
const (
	DNSRecordOwnerGameServer DNSRecordOwnerKind = "GameServer"
	DNSRecordOwnerAdmin      DNSRecordOwnerKind = "Admin"
)

// DNSRecordOwner names the owner of a DNSRecordSet.
type DNSRecordOwner struct {
	// Kind is GameServer (operator-managed) or Admin (created through the API).
	// +kubebuilder:validation:Required
	Kind DNSRecordOwnerKind `json:"kind"`
	// Name is the owning GameServer's name. Required for GameServer owners.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	Name string `json:"name,omitempty"`
}

// DNSRecordSetSpec is the desired records of one owner.
// +kubebuilder:validation:XValidation:rule="self.owner.kind != 'GameServer' || !has(self.records) || self.records.all(r, r.type in ['A','AAAA','SRV'])",message="GameServer record sets may only contain A, AAAA and SRV records"
// +kubebuilder:validation:XValidation:rule="self.owner.kind != 'GameServer' || (has(self.owner.name) && size(self.owner.name) > 0)",message="owner.name is required for GameServer record sets"
// +kubebuilder:validation:XValidation:rule="self.owner.kind != 'Admin' || (has(self.zone) && size(self.zone) > 0)",message="zone is required for Admin record sets"
type DNSRecordSetSpec struct {
	// Owner is what the record set belongs to.
	// +kubebuilder:validation:Required
	Owner DNSRecordOwner `json:"owner"`

	// Zone is the zone the records belong to. Set for Admin record sets only;
	// GameServer record sets are routed to a zone by the hub.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	Zone string `json:"zone,omitempty"`

	// Records are the desired records.
	// +kubebuilder:validation:MaxItems=64
	// +optional
	Records []DNSRecord `json:"records,omitempty"`
}

// DNSRecordStatus is the observed state of one desired record.
type DNSRecordStatus struct {
	// Name is the owner name of the record.
	Name string `json:"name"`
	// Type is the record type.
	Type DNSRecordType `json:"type"`
	// Zone is the zone the record was routed to.
	// +optional
	Zone string `json:"zone,omitempty"`
	// State is the publication state.
	// +optional
	State DNSRecordState `json:"state,omitempty"`
	// Reason explains a non-Published state.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Reason string `json:"reason,omitempty"`
	// AppliedValues are the values currently in the zone.
	// +optional
	AppliedValues []string `json:"appliedValues,omitempty"`
	// LastAppliedTime is when the values were last written.
	// +optional
	LastAppliedTime *metav1.Time `json:"lastAppliedTime,omitempty"`
}

// DNSRecordSetStatus is the observed state of a DNSRecordSet.
type DNSRecordSetStatus struct {
	// ObservedGeneration is the spec generation the status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Records is the per-record publication state.
	// +optional
	Records []DNSRecordStatus `json:"records,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=dnsrs
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Owner",type=string,JSONPath=`.spec.owner.name`
// +kubebuilder:rbac:groups=gameplane.local,resources=dnsrecordsets,verbs=get;list;watch;create;update;patch;delete

// DNSRecordSet is the desired DNS records of one owner and their publication state.
// GameServer record sets are created, updated and deleted by the operator, with an
// owner reference to the GameServer.
type DNSRecordSet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +kubebuilder:validation:Required
	Spec   DNSRecordSetSpec   `json:"spec"`
	Status DNSRecordSetStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// DNSRecordSetList is a list of DNSRecordSets.
type DNSRecordSetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DNSRecordSet `json:"items"`
}

// init registers DNSRecordSet types with the scheme builder.
func init() {
	SchemeBuilder.Register(&DNSRecordSet{}, &DNSRecordSetList{})
}
