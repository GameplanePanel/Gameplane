package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestNetworkingEditBlocksApplyToDedicatedMutationsAndDelegation(t *testing.T) {
	f := newPolicy(t)
	one, two := target("one"), target("two")
	sc := scope.WorkloadIdentity{Cluster: one.Cluster, RegistrationUID: one.RegistrationUID, Namespace: one.Namespace, NamespaceUID: one.NamespaceUID}
	const credentials = "tunnel.credentials"
	const ports = "tunnel.frp.remotePorts"
	actions := []struct{ id, field string }{
		{"tunnelCredentials.replace", credentials}, {"tunnelCredentials.remove", credentials},
		{"network.mappings.add", ports}, {"network.mappings.edit", ports}, {"network.mappings.remove", ports},
	}
	grants := []sa.Grant{{Action: "settings.networking.view", Selectors: []sa.Selector{{Field: credentials}, {Field: ports}}}}
	for _, a := range actions {
		grants = append(grants, sa.Grant{Action: a.id})
	}
	f.direct(one, "", grants...)
	f.direct(two, "", grants...)
	f.binding(one, "network-operator", one.Namespace, one.NamespaceUID, "viewer")
	gates := supported()
	gates.Resolve = func(_ Request, a sa.Action) ([]Request, bool) {
		switch a.Check {
		case "redacted-field", "redacted-uid-projection", "credential-recipient", "each-mapping-change":
			return nil, true
		}
		return nil, false
	}
	before := f.snap(one)
	for _, fieldID := range []string{credentials, ports} {
		status(t, before, field("settings.networking.edit", fieldID), Denied)
	}
	// An independent broad grant must not bypass a field-specific Block.
	f.exec(`INSERT INTO role_permissions(role_name,permission) VALUES ('network-operator','servers:read'),('network-operator','servers:write')`)
	f.exec(`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('network-hold','viewer','local','registration-a','games','namespace-a','one','one-uid','settings.networking.edit','[]')`)
	for _, fieldID := range []string{credentials, ports, "hostname", ""} {
		selectors := "[]"
		if fieldID != "" {
			selectors = `[{"field":"` + fieldID + `"}]`
		}
		f.exec("UPDATE access_blocks SET selectors=? WHERE id='network-hold'", selectors)
		after, sibling := f.snap(one), f.snap(two)
		for _, mutation := range actions {
			duty := []sa.Grant{{Action: mutation.id}}
			blocked := fieldID == "" || fieldID == mutation.field
			if !before.CanTransfer(duty) || after.CanTransfer(duty) == blocked || !sibling.CanTransfer(duty) {
				t.Fatalf("%s transfer with edit Block on %q", mutation.id, fieldID)
			}
			sources, err := ScopeBlocks(t.Context(), f.replica.DB, alex, sc, duty)
			if err != nil || blocked && (len(sources) != 1 || sources[0].ID != "network-hold") || !blocked && len(sources) != 0 {
				t.Fatalf("%s scope transfer with edit Block on %q: %+v %v", mutation.id, fieldID, sources, err)
			}
			view := req("settings.networking.view")
			view.Selector.Field = mutation.field
			status(t, after, view, Permitted)
			a, ok := sa.Lookup(mutation.id)
			if !ok || len(a.Operations) == 0 {
				t.Fatal("missing operation for", mutation.id)
			}
			for _, op := range a.Operations {
				call := Request{Action: mutation.id, Operation: op}
				change := Preview(before, after, []Request{call}, gates)[0]
				got := after.Decide(call, gates)
				if change.Before.Status != Permitted || sibling.Decide(call, gates).Status != Permitted || change.After.Status != got.Status {
					t.Fatalf("%s with %q: inconsistent preview or sibling %+v", mutation.id, fieldID, change)
				}
				if blocked {
					if got.Status != Denied || len(got.Grants) < 2 || len(got.Blocks) != 1 || got.Blocks[0].ID != "network-hold" || got.Blocks[0].Role != "viewer" {
						t.Fatalf("%s %v missing field Block: %+v", mutation.id, op, got)
					}
				} else if got.Status != Permitted || len(got.Blocks) != 0 {
					t.Fatalf("%s %v denied by adjacent field %q: %+v", mutation.id, op, fieldID, got)
				}
			}
		}
	}
}
