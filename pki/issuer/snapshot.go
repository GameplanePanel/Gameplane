package issuer

import (
	"encoding/json"
	"fmt"
	"time"
)

// Keys of the status that carry a Snapshot. They hold names and dates only.
const (
	caNotAfterKey   = "installCANotAfter"
	certificatesKey = "certificates"
)

// status returns what the last good pass saw as keys of the public status. A
// later pass that fails leaves them as they are: the certificates still end.
func (s Snapshot) status() map[string]string {
	if s.CANotAfter.IsZero() {
		return nil
	}
	// A map of plain names and times always encodes; keys come out sorted.
	certificates, _ := json.Marshal(s.Certificates)
	return map[string]string{
		caNotAfterKey:   s.CANotAfter.UTC().Format(time.RFC3339),
		certificatesKey: string(certificates),
	}
}

// ParseStatus reads the ends of the CA and the certificates back from the
// status ConfigMap. ok is false while the issuer has not finished a pass.
func ParseStatus(status map[string]string) (seen Snapshot, ok bool, err error) {
	if status[caNotAfterKey] == "" {
		return Snapshot{}, false, nil
	}
	seen.CAFingerprint = status["installCAFingerprint"]
	if seen.CANotAfter, err = time.Parse(time.RFC3339, status[caNotAfterKey]); err != nil {
		return Snapshot{}, false, fmt.Errorf("%s: %w", caNotAfterKey, err)
	}
	if err := json.Unmarshal([]byte(status[certificatesKey]), &seen.Certificates); err != nil {
		return Snapshot{}, false, fmt.Errorf("%s: %w", certificatesKey, err)
	}
	return seen, true, nil
}
