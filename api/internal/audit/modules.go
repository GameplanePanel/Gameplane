package audit

// EventModuleUpdateConfirmed is recorded before a module moves to a version
// whose release notes needed a confirmation (spec 059, FR-024). It is the first
// word of the audit target, like the theme events.
const EventModuleUpdateConfirmed = "module.update_confirmed"

// ModuleUpdateConfirmation describes a confirmed module update.
type ModuleUpdateConfirmation struct {
	Module, Source, From, To string
	// Notes is the fingerprint of the release notes that were confirmed.
	Notes string
}

// Target builds the audit target of c.
func (c ModuleUpdateConfirmation) Target() string {
	return ThemeTarget(EventModuleUpdateConfirmed,
		"module", c.Module, "source", c.Source, "from", c.From, "to", c.To, "notes", c.Notes)
}
