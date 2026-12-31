package audit

import "testing"

func TestModuleUpdateConfirmationTarget(t *testing.T) {
	got := ModuleUpdateConfirmation{Module: "arena", Source: "official", From: "1.0.0", To: "2.0.0", Notes: "sha256:abc"}.Target()
	if want := "module.update_confirmed module=arena source=official from=1.0.0 to=2.0.0 notes=sha256:abc"; got != want {
		t.Errorf("target = %q, want %q", got, want)
	}
}
