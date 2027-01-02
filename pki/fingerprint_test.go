package pki

import "testing"

func TestFingerprintOf(t *testing.T) {
	ca := newCA(t)
	if got, err := FingerprintOf(ca.Bundle()); err != nil || got != ca.Fingerprint() {
		t.Fatalf("%q, %v; want %q", got, err, ca.Fingerprint())
	}
	if _, err := FingerprintOf(nil); err == nil {
		t.Fatal("an empty file has a fingerprint")
	}
}
