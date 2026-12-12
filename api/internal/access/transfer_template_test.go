package access

import (
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestTransferAndRemovalOfSuspendedTemplateGrants(t *testing.T) {
	const identity = "oci:registry/game#signer"
	ref := &sa.PermissionReference{Template: identity, ID: "match", Definition: "reviewed-v1"}
	pause := sa.Selector{ActionID: "pause", Template: identity, Definition: ref.Definition}
	resume := sa.Selector{ActionID: "resume", Template: identity, Definition: ref.Definition}
	requested := sa.Grant{Action: "actions.run", TemplatePermission: ref, Selectors: []sa.Selector{pause, resume}}
	target := target("eu")
	target.Template = identity
	target.Definitions = map[string]string{"match": ref.Definition}
	admin := Snapshot{enabled: true, PrimaryAdmin: true, UserID: 1, Target: target}
	if admin.CanTransfer([]sa.Grant{requested}) || !admin.CanRemove([]sa.Grant{requested}) {
		t.Fatal("an unapproved definition is eligible only for primary-admin cleanup")
	}
	delegate := admin
	delegate.PrimaryAdmin = false
	if delegate.CanRemove([]sa.Grant{requested}) {
		t.Fatal("delegate removed a dormant assignment")
	}
	admin.approved = map[string]approved{"match": {definition: ref.Definition, grant: sa.Grant{Action: requested.Action, Selectors: []sa.Selector{pause}}}}
	if admin.CanTransfer([]sa.Grant{requested}) || !admin.CanRemove([]sa.Grant{requested}) {
		t.Fatal("partial selector approval was widened or could not be removed")
	}
	admin.blocks = []block{{action: "actions.run", selectors: []sa.Selector{pause}}}
	if admin.CanRemove([]sa.Grant{requested}) {
		t.Fatal("primary-admin cleanup ignored an effective Block")
	}
}
