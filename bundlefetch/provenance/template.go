// Package provenance binds a verified bundle to the admitted GameTemplate
// content independently of its display name or installation alias.
package provenance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// TemplateProof is recorded by the operator only after signature verification.
type TemplateProof struct {
	Identity    string `json:"identity"`
	Bundle      string `json:"bundle"`
	TemplateUID string `json:"templateUid"`
	ModuleUID   string `json:"moduleUid"`
	SpecDigest  string `json:"specDigest"`
}

// ProofAnnotation locates an immutable, operator-owned verification record.
const ProofAnnotation = "gameplane.local/access-proof"

// PendingProof marks the interval before the API server has assigned the UID
// and defaulted the spec needed for the immutable proof.
const PendingProof = "pending"

// SpecDigest hashes the same JSON representation for typed and unstructured
// Kubernetes clients. Preserve numeric precision while sorting object keys.
func SpecDigest(spec any) (string, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("encode template: %w", err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var normalized map[string]any
	if err := d.Decode(&normalized); err != nil {
		return "", fmt.Errorf("decode canonical template: %w", err)
	}
	// Decode produced only JSON values and preserved each valid number.
	raw, _ = json.Marshal(normalized)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// Name includes signer, source, installed identities and reviewed content.
func (p TemplateProof) Name() string {
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	return "gp-access-" + hex.EncodeToString(sum[:])
}
