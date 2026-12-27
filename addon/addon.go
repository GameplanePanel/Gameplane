package addon

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Name is the short name of an add-on. It is the chart name without the
// "gameplane-" prefix.
type Name string

// The seven add-ons.
const (
	DNS               Name = "dns"
	SFTP              Name = "sftp"
	MCPServer         Name = "mcp-server"
	AuditSyslogBridge Name = "audit-syslog-bridge"
	TelemetryReceiver Name = "telemetry-receiver"
	Monitoring        Name = "monitoring"
	NodeDiagnostics   Name = "node-diagnostics"
)

const (
	// Label is set on every presence record; its value is the add-on name.
	Label = "gameplane.local/addon"
	// Schema is the record layout this package reads.
	Schema = "1"

	recordPrefix = "gameplane-addon-"
	chartPrefix  = "gameplane-"
)

// Keys of a presence record's data.
const (
	KeyVersion = "version"
	KeySchema  = "schema"

	KeySFTPPublicAddress      = "publicAddress"
	KeySFTPPort               = "port"
	KeySFTPHostKeySecret      = "hostKeySecret"
	KeySFTPServiceTokenSecret = "serviceTokenSecret"
	KeySFTPLocal              = "local"
	KeySFTPNodePortService    = "nodePortService"

	KeyBridgeWebhookURL = "webhookURL"

	KeyTelemetryIngestURL = "ingestURL"

	KeyDiagnosticsNamespace    = "namespace"
	KeyDiagnosticsStorageClass = "storageClass"
)

// ErrUnknownName is returned for a name that is not one of the seven add-ons.
var ErrUnknownName = errors.New("unknown add-on")

// ErrUnknownSchema is returned for a record written in a layout this build
// does not know. The add-on is installed, but nothing in the record is used.
var ErrUnknownSchema = errors.New("unknown presence record schema")

// ErrNoVersion is returned for a record without a version.
var ErrNoVersion = errors.New("presence record has no version")

// Names returns the seven add-ons in the order they are listed to an admin.
func Names() []Name {
	return []Name{DNS, SFTP, MCPServer, AuditSyslogBridge, TelemetryReceiver, Monitoring, NodeDiagnostics}
}

// Known reports whether n is one of the seven add-ons.
func Known(n Name) bool {
	for _, k := range Names() {
		if k == n {
			return true
		}
	}
	return false
}

// RecordName is the name of the add-on's presence record.
func RecordName(n Name) string { return recordPrefix + string(n) }

// ChartName is the name of the add-on's chart, which is also its release name.
func ChartName(n Name) string { return chartPrefix + string(n) }

// Keys returns the data keys a record of n may carry, the common ones first.
func Keys(n Name) []string {
	keys := []string{KeyVersion, KeySchema}
	switch n {
	case SFTP:
		keys = append(keys, KeySFTPPublicAddress, KeySFTPPort, KeySFTPHostKeySecret, KeySFTPServiceTokenSecret, KeySFTPLocal, KeySFTPNodePortService)
	case AuditSyslogBridge:
		keys = append(keys, KeyBridgeWebhookURL)
	case TelemetryReceiver:
		keys = append(keys, KeyTelemetryIngestURL)
	case NodeDiagnostics:
		keys = append(keys, KeyDiagnosticsNamespace, KeyDiagnosticsStorageClass)
	case DNS, MCPServer, Monitoring:
	}
	return keys
}

// Record is a decoded presence record.
type Record struct {
	Name    Name
	Version string

	SFTP        *SFTPRecord
	Bridge      *BridgeRecord
	Telemetry   *TelemetryRecord
	Diagnostics *DiagnosticsRecord
}

// SFTPRecord is what the API shows on the SFTP cards, and where it finds the
// host key and the local service token. It names Secrets; it never holds one.
type SFTPRecord struct {
	PublicAddress string
	Port          int
	HostKeySecret string
	// ServiceTokenSecret names the Secret with the local service token. It is
	// empty unless Local is true.
	ServiceTokenSecret string
	// Local is true when the endpoint signs in to this cluster's API with the
	// local service token.
	Local bool
	// NodePortService names the Service whose node port, picked by Kubernetes,
	// is the port users reach. It is empty when Port is that port.
	NodePortService string
}

// BridgeRecord is where the API posts audit events.
type BridgeRecord struct {
	WebhookURL string
}

// TelemetryRecord is where the API sends reports when no other endpoint is set.
type TelemetryRecord struct {
	IngestURL string
}

// DiagnosticsRecord is what the operator needs for node captures.
type DiagnosticsRecord struct {
	Namespace    string
	StorageClass string
}

// Decode reads the data of the presence record of n. It returns
// ErrUnknownName, ErrUnknownSchema or ErrNoVersion wrapped with the detail;
// a caller reports each of them as an unreadable record.
func Decode(n Name, data map[string]string) (Record, error) {
	if !Known(n) {
		return Record{}, fmt.Errorf("%w: %q", ErrUnknownName, string(n))
	}
	if schema := data[KeySchema]; schema != Schema {
		return Record{}, fmt.Errorf("%w: %q", ErrUnknownSchema, schema)
	}
	version := strings.TrimSpace(data[KeyVersion])
	if version == "" {
		return Record{}, fmt.Errorf("%w: %s", ErrNoVersion, RecordName(n))
	}
	rec := Record{Name: n, Version: version}
	switch n {
	case SFTP:
		sftp := &SFTPRecord{
			PublicAddress:      data[KeySFTPPublicAddress],
			HostKeySecret:      data[KeySFTPHostKeySecret],
			ServiceTokenSecret: data[KeySFTPServiceTokenSecret],
			Local:              data[KeySFTPLocal] == "true",
			NodePortService:    data[KeySFTPNodePortService],
		}
		if raw := data[KeySFTPPort]; raw != "" {
			port, err := strconv.Atoi(raw)
			if err != nil || port < 1 || port > 65535 {
				return Record{}, fmt.Errorf("%s: %s %q is not a port", RecordName(n), KeySFTPPort, raw)
			}
			sftp.Port = port
		}
		rec.SFTP = sftp
	case AuditSyslogBridge:
		rec.Bridge = &BridgeRecord{WebhookURL: data[KeyBridgeWebhookURL]}
	case TelemetryReceiver:
		rec.Telemetry = &TelemetryRecord{IngestURL: data[KeyTelemetryIngestURL]}
	case NodeDiagnostics:
		rec.Diagnostics = &DiagnosticsRecord{
			Namespace:    data[KeyDiagnosticsNamespace],
			StorageClass: data[KeyDiagnosticsStorageClass],
		}
	case DNS, MCPServer, Monitoring:
	}
	return rec, nil
}

// VersionState compares an add-on's version with the version of the part
// that reads the record.
type VersionState string

// The states an admin sees.
const (
	StateOK         VersionState = "ok"
	StateBehind     VersionState = "behind"
	StateAhead      VersionState = "ahead"
	StateUnreadable VersionState = "unreadable"
)

// State compares the version in a record with the reader's own version.
// Add-on charts carry the Gameplane version, so anything but an equal version
// means one of the two has not been upgraded yet. A record version that cannot
// be parsed gives StateUnreadable, unless both strings are equal. A reader
// without a release version (a development build, "dev" or "edge") cannot
// compare: it takes every readable record as StateOK, so its add-ons work.
func State(recordVersion, ownVersion string) VersionState {
	recordVersion = strings.TrimPrefix(strings.TrimSpace(recordVersion), "v")
	ownVersion = strings.TrimPrefix(strings.TrimSpace(ownVersion), "v")
	if recordVersion != "" && recordVersion == ownVersion {
		return StateOK
	}
	rec, ok := parseVersion(recordVersion)
	if !ok {
		return StateUnreadable
	}
	own, ok := parseVersion(ownVersion)
	if !ok {
		return StateOK
	}
	switch c := rec.compare(own); {
	case c < 0:
		return StateBehind
	case c > 0:
		return StateAhead
	default:
		return StateOK
	}
}

// version is a semantic version without build metadata.
type version struct {
	core [3]int
	pre  []string
}

func parseVersion(s string) (version, bool) {
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var v version
	core, pre, hasPre := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return version{}, false
		}
		v.core[i] = n
	}
	if hasPre {
		if pre == "" {
			return version{}, false
		}
		v.pre = strings.Split(pre, ".")
		for _, id := range v.pre {
			if id == "" {
				return version{}, false
			}
		}
	}
	return v, true
}

// compare follows semantic versioning: a pre-release sorts before its
// release, numeric identifiers sort as numbers and before text ones.
func (v version) compare(o version) int {
	for i := range v.core {
		if v.core[i] != o.core[i] {
			return sign(v.core[i] - o.core[i])
		}
	}
	switch {
	case len(v.pre) == 0 && len(o.pre) == 0:
		return 0
	case len(v.pre) == 0:
		return 1
	case len(o.pre) == 0:
		return -1
	}
	for i := 0; i < len(v.pre) && i < len(o.pre); i++ {
		if c := compareIdentifier(v.pre[i], o.pre[i]); c != 0 {
			return c
		}
	}
	return sign(len(v.pre) - len(o.pre))
}

func compareIdentifier(a, b string) int {
	an, aErr := strconv.Atoi(a)
	bn, bErr := strconv.Atoi(b)
	switch {
	case aErr == nil && bErr == nil:
		return sign(an - bn)
	case aErr == nil:
		return -1
	case bErr == nil:
		return 1
	}
	return strings.Compare(a, b)
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}
