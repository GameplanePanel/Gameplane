package access

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestPublicationImpactSharesOnlyTemplateInputs(t *testing.T) {
	f := inventoryPolicy(t)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	server, _, _ := installedCommandFixture()
	server.Object = &unstructured.Unstructured{Object: map[string]any{}}
	original := quickCandidate(t, server)
	choice := original.QuickActions[0]
	prior, err := emptyPublication(original.Identity).Propose(original, PublicationChange{Operation: "publish-permission", ID: choice.ID}, 1)
	if err != nil {
		t.Fatal(err)
	}
	server.Target.Definitions = map[string]string{choice.ID: choice.Definition}
	// A large, unchanged set must not produce a query per permission.
	for i := range 32 {
		id := fmt.Sprintf("see-%02d", i)
		server.Target.Definitions[id] = "v1"
		prior.Permissions[id] = PublishedPermission{Definition: "v1", Epoch: 1, Grant: sa.Grant{Action: "server.view"}}
	}
	f.saveMapping(prior, server.Target)
	f.direct(server.Target, "", sa.Grant{Action: "server.view"}, sa.Grant{Action: choice.Action,
		TemplatePermission: &sa.PermissionReference{ID: choice.ID, Definition: choice.Definition, Template: original.Identity}})
	const blocked, dormant, unassigned int64 = 40, 41, 42
	for _, id := range []int64{blocked, dormant, unassigned} {
		f.exec("INSERT INTO users(id,username,role) VALUES (?,?,'assigned-only')", id, fmt.Sprintf("member-%d", id))
		if id != unassigned {
			f.exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
                SELECT ?,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants FROM server_access_memberships WHERE user_id=?`, id, alex)
		}
	}
	f.exec("UPDATE users SET suspended=1 WHERE id=?", dormant)
	selectors, err := json.Marshal(prior.Permissions[choice.ID].Grant.Selectors)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
        VALUES('hold',?,'local','registration-a','games','namespace-a','game','game-uid','actions.run',?)`, blocked, string(selectors))

	server.commandEntry("pause")["command"] = "mp_unpause_match"
	changed := quickCandidate(t, server)
	server.Target.Definitions[choice.ID] = changed.QuickActions[0].Definition
	next, err := prior.Propose(changed, PublicationChange{Operation: "reapprove", ID: choice.ID}, 2)
	if err != nil {
		t.Fatal(err)
	}
	request := server.Request(choice.Action, choice.Selector, Projection(choice.Action))
	tx, err := beginPolicyRead(ctx, f.replica)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	reader := &inventoryCounter{Reader: tx}
	compare, err := PreparePublicationImpact(ctx, reader, server.Target, next, server.Gates(ctx))
	if err != nil {
		t.Fatal(err)
	}
	// One review and approval read, one for contributions, one for proposed history.
	if reader.queries > 3 {
		t.Fatalf("preparing 33 permissions took %d queries", reader.queries)
	}
	checked := map[int64]Decision{}
	for _, id := range []int64{alex, blocked, dormant, unassigned, alex} {
		reader.queries = 0
		changes, err := compare(id)
		if err != nil {
			t.Fatal(err)
		}
		// Three actor reads, one membership and one Block read.
		if reader.queries > 5 {
			t.Fatalf("subject %d repeated review reads: %d", id, reader.queries)
		}
		i := slices.IndexFunc(changes, func(d Change) bool { return d.After.Request == request })
		if i < 0 {
			t.Fatalf("missing command in preview for %d", id)
		}
		d := changes[i]
		if d.Before.Status == Permitted || (d.After.Status == Permitted) != (id == alex || id == dormant) ||
			(len(d.After.Blocks) != 0) != (id == blocked) || d.After.ConsoleShortcut {
			t.Fatalf("subject %d inherited another subject's authority: %+v", id, d)
		}
		if earlier, ok := checked[id]; ok && !reflect.DeepEqual(earlier, d.After) {
			t.Fatalf("subject %d changed during the review", id)
		}
		checked[id] = d.After
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	f.saveMapping(next, server.Target)
	for id, want := range checked {
		live, err := LoadIn(ctx, f.replica.DB, id, server.Target)
		if err != nil {
			t.Fatal(err)
		}
		actual := live.Decide(request, server.Gates(ctx))
		if id == dormant {
			if actual.Status == Permitted {
				t.Fatal("reactivation preview granted a suspended account access")
			}
		} else if !reflect.DeepEqual(want, actual) {
			t.Fatalf("preview for %d: %+v, dispatch: %+v", id, want, actual)
		}
	}
}

func TestPublicationReviewKeepsSuspensionsAndObservationsOnTheirUIDAndEpoch(t *testing.T) {
	f := inventoryPolicy(t)
	ctx := t.Context()
	x := target("arena")
	x.Template = fileOrigin
	x.Definitions = map[string]string{"config": "v1"}
	x.Departures = map[string]string{"config": "first"}
	c := fileMapping("v1", "files.read", "data", "subtree")
	p := f.nextMapping(c, 1)
	f.saveMapping(p, x)
	f.direct(x, "", sa.Grant{Action: "server.view"}, sa.Grant{Action: "files.read", TemplatePermission: &sa.PermissionReference{Template: fileOrigin, ID: "config", Definition: "v1"}})
	check := func(p Publication, before, after bool) {
		t.Helper()
		compare, err := PreparePublicationImpact(ctx, f.replica.DB, x, p, supported())
		if err != nil {
			t.Fatal(err)
		}
		all, err := compare(alex)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(all, func(d Change) bool {
			return d.After.Request.Action == "files.read" && d.After.Request.Selector.Path == "data"
		})
		if i < 0 {
			if before || after {
				t.Fatal("missing active selection")
			}
		} else if (all[i].Before.Status == Permitted) != before || (all[i].After.Status == Permitted) != after {
			t.Fatalf("wrong history decision: %+v", all[i])
		}
		// A prospective decision must also agree with an exact path read
		// when a fully dormant grant has no preview selectors to enumerate.
		snap, err := PreviewPublication(ctx, f.replica.DB, alex, x, p)
		if err != nil {
			t.Fatal(err)
		}
		checkedPathIn(ctx, t, snap, "data/save", after)
	}
	check(p, true, true)
	x.Departures["config"] = "different"
	check(p, false, false)
	renewed := f.nextMapping(c, 2)
	check(renewed, false, true)
	hold := func(uid string, epoch int64) {
		f.exec(`INSERT INTO access_template_suspensions(registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch)
            VALUES (?,?,?,?,'config',?)`, x.RegistrationUID, x.NamespaceUID, uid, x.Template, epoch)
	}
	hold("other", 2)
	hold(x.UID, 1)
	x.Departures["config"] = "first"
	check(p, false, false)
	check(renewed, false, true)
	hold(x.UID, 2)
	check(renewed, false, false)
	other := renewed
	other.Identity = "other"
	if compare, err := PreparePublicationImpact(ctx, f.replica.DB, x, other, supported()); !errors.Is(err, db.ErrAccessChange) || compare != nil {
		t.Fatal("reviewed an unrelated publication")
	}
	fault := errors.New("lost history")
	reader := &failingInventoryReader{Reader: f.replica.DB, table: "access_template_permissions", failure: fault}
	if compare, err := PreparePublicationImpact(ctx, reader, x, renewed, supported()); !errors.Is(err, fault) || compare != nil {
		t.Fatalf("continued after partial approval read: %v", err)
	}
}

func TestCommandDefinitionMemoizationIsPrivateToTheReview(t *testing.T) {
	server, _, request := installedCommandFixture()
	gates := server.Gates(t.Context())
	review := gates.forPublicationReview()
	if gates.server == review.server || gates.server.reviewCommands != nil || len(review.server.reviewCommands) != 1 {
		t.Fatal("review commands escaped to the live server")
	}
	selected := sa.Selector{ActionID: "pause"}
	for _, sel := range []sa.Selector{selected, {ActionID: "pause", Field: "extra"}, {ActionID: "missing"}} {
		want := server.Request(request.Action, sel, request.Operation)
		if got := review.server.Request(request.Action, sel, request.Operation); got != want {
			t.Fatalf("qualified %v as %v instead of %v", sel, got, want)
		}
	}
	server.commandEntry("pause")["command"] = "mp_unpause_match"
	current := gates.server.Request(request.Action, selected, request.Operation)
	if current.Selector.Definition == "" || current == request {
		t.Fatal("live dispatch reused the prior review")
	}
	if got := gates.forPublicationReview().server.Request(request.Action, selected, request.Operation); got != current {
		t.Fatal("new review reused the old command")
	}
}
