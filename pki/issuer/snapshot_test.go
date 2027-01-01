package issuer

import (
	"errors"
	"maps"
	"testing"
	"time"
)

func TestStatusCarriesTheEnds(t *testing.T) {
	store := newMemory(`[{"role":"api","serves":true,"calls":true,"dnsNames":["gameplane-api"]}]`)
	i, _ := newIssuer(t, store, nil)
	if _, ok, err := ParseStatus(nil); ok || err != nil {
		t.Fatalf("no status yet: %v, %v", ok, err)
	}
	pass(t, i)
	want := i.Snapshot()
	got, ok, err := ParseStatus(store.published[Status])
	if err != nil || !ok {
		t.Fatalf("ParseStatus: %v, %v", ok, err)
	}
	same := func(a, b Certificate) bool { return a.Role == b.Role && a.NotAfter.Equal(b.NotAfter) }
	if got.CAFingerprint != want.CAFingerprint || !got.CANotAfter.Equal(want.CANotAfter) ||
		len(got.Certificates) != 1 || !maps.EqualFunc(got.Certificates, want.Certificates, same) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// A pass that fails must not hide that the certificates end.
	if err := i.publish(t.Context(), nil, replacement{}, errors.New("no CA")); err != nil {
		t.Fatal(err)
	}
	after, ok, err := ParseStatus(store.published[Status])
	if err != nil || !ok || !after.CANotAfter.Equal(want.CANotAfter) || len(after.Certificates) != 1 {
		t.Fatalf("after a failed pass: %+v, %v, %v", after, ok, err)
	}
}

func TestParseStatusRefusesGarbage(t *testing.T) {
	day := time.Unix(0, 0).UTC().Format(time.RFC3339)
	for name, status := range map[string]map[string]string{
		"date":         {caNotAfterKey: "soon", certificatesKey: "{}"},
		"certificates": {caNotAfterKey: day, certificatesKey: "["},
		"missing list": {caNotAfterKey: day},
	} {
		if _, ok, err := ParseStatus(status); ok || err == nil {
			t.Errorf("%s: ok %v, err %v", name, ok, err)
		}
	}
}
