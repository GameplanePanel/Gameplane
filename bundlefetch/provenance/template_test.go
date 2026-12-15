package provenance

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProofPinsCanonicalContentAndInstalledIdentities(t *testing.T) {
	one, err := SpecDigest(map[string]any{"b": json.Number("9007199254740993"), "a": "value"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := SpecDigest(struct {
		A string `json:"a"`
		B int64  `json:"b"`
	}{"value", 9007199254740993})
	if err != nil || two != one {
		t.Fatalf("typed/unstructured mismatch %s %s %v", one, two, err)
	}
	different, _ := SpecDigest(map[string]any{"a": "value", "b": int64(9007199254740992)})
	if different == one {
		t.Fatal("lost numeric precision")
	}
	for _, bad := range []any{func() {}, []int{1}} {
		if _, err := SpecDigest(bad); err == nil {
			t.Fatalf("accepted invalid spec of type %T", bad)
		}
	}
	p := TemplateProof{Identity: "signer/source", Bundle: "sha256:11", TemplateUID: "t", ModuleUID: "m", SpecDigest: one}
	if !strings.HasPrefix(p.Name(), "gp-access-") {
		t.Fatal(p.Name())
	}
	for _, change := range []func(*TemplateProof){func(v *TemplateProof) { v.Identity = "fork" }, func(v *TemplateProof) { v.Bundle = "other" }, func(v *TemplateProof) { v.TemplateUID = "replacement" }, func(v *TemplateProof) { v.ModuleUID = "replacement" }, func(v *TemplateProof) { v.SpecDigest = different }} {
		modified := p
		change(&modified)
		if p.Name() == modified.Name() {
			t.Fatal("stale proof reused", modified)
		}
	}
}
