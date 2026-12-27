package access

import (
	"slices"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// A console shortcut is independent of delegation. It cannot supply a
// Players capability, a transferable command grant or a template approval.
func (s Snapshot) commandDecision(req Request, a sa.Action, gates Gates, visiting map[Request]bool) Decision {
	server := gates.server
	named := Decision{Request: req, Status: Unavailable}
	if !s.currentCommand(server, req.Selector) {
		return named
	}
	installed := server.installedCommands()
	if s.reviewedCommand(req.Selector) || s.PrimaryAdmin && installed {
		named = s.decideEffects(req, a, gates, visiting)
	}
	if !installed {
		return named
	}
	console := s.decide(server.consoleRequest(), gates, visiting)
	if console.Status != Permitted {
		return named
	}
	effects, ok := sa.ConsoleEffects(server.templateSpec, server.commandEntry(req.Selector.ActionID))
	if !ok {
		return Decision{Request: req, Status: Unavailable}
	}
	d := Decision{Request: req, Status: Denied, Needed: []Decision{console}, Grants: console.Grants}
	d.Blocks = append(s.blockSources(req), s.consoleBlocks(effects)...)
	if len(d.Blocks) != 0 {
		return d
	}
	// Keep independent grant sources in the review, including when the
	// person could already run this command from the console.
	if named.Status == Permitted {
		for _, source := range named.Grants {
			if !slices.Contains(d.Grants, source) {
				d.Grants = append(d.Grants, source)
			}
		}
	}
	d.Status, d.ConsoleShortcut = Permitted, true
	return d
}

// An installed shortcut needs no player integration or extra grant. Explicit
// Blocks on a known operation or its required view still suppress the button.
func (s Snapshot) consoleBlocks(effects []string) []Source {
	var blocks []Source
	for _, id := range effects {
		blocks = append(blocks, s.blockSources(Request{Action: id})...)
		a, _ := sa.Lookup(id)
		for _, view := range a.Required {
			blocks = append(blocks, s.blockSources(Request{Action: view})...)
		}
		// A native ban can target a connected player without a roster lookup.
		if id == "players.ban" {
			blocks = append(blocks, s.blockSources(Request{Action: "players.roster"})...)
		}
	}
	return blocks
}

// BlocksConsoleLines checks effects that become visible only after rendering
// a shortcut's parameters. It does not authorize a command or filter raw input.
func (s Snapshot) BlocksConsoleLines(lines []string) bool {
	for _, line := range lines {
		if len(s.consoleBlocks(sa.ConsoleLineEffects(line))) > 0 {
			return true
		}
	}
	return false
}
