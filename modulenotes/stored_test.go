package modulenotes

import "testing"

func TestStoredNames(t *testing.T) {
	a, b := OfferedName("official", "mc"), OfferedName("other", "mc")
	if a == b {
		t.Error("two sources share one ConfigMap")
	}
	// Pinned: a changed name would orphan the ConfigMaps of running clusters.
	if want := "module-changelog-45ecec2a499dfcbd"; a != want {
		t.Errorf("name = %q, want %q", a, want)
	}
	if got := InstalledName("mc"); got != "mc-changelog" {
		t.Errorf("installed name = %q", got)
	}
}
