package access

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

const fileOrigin = "oci:example.test/game#verified"

func fileMapping(definition, action, path, mode string) sa.Candidate {
	return sa.Candidate{Identity: fileOrigin, Permissions: []sa.PermissionDefinition{{
		ID: "config", Action: action, Definition: definition, Selector: sa.Selector{Path: path, Mode: mode},
	}}}
}

func (f fixture) nextMapping(c sa.Candidate, epoch int64) Publication {
	f.t.Helper()
	ctx := f.t.Context()
	before, err := ReadPublication(ctx, f.replica.DB, c.Identity)
	if err != nil {
		f.t.Fatal(err)
	}
	after, err := before.Propose(c, PublicationChange{Operation: "reapprove", ID: c.Permissions[0].ID}, epoch)
	if err != nil {
		f.t.Fatal(err)
	}
	return after
}

func (f fixture) saveMapping(p Publication, targets ...Target) {
	f.t.Helper()
	ctx := f.t.Context()
	tx, err := f.writer.BeginUserManagement(ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	before, err := ReadPublication(ctx, tx, p.Identity)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := SavePublication(ctx, tx, p); err != nil {
		f.t.Fatal(err)
	}
	if err := SaveReviewedDepartures(ctx, tx, before, p, targets); err != nil {
		f.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
	read, err := ReadPublication(ctx, f.replica.DB, p.Identity)
	if err != nil || !reflect.DeepEqual(read, p) {
		f.t.Fatalf("reloaded publication changed: %v", err)
	}
}

func checkedPath(t *testing.T, snap Snapshot, path string, allowed bool) Decision {
	t.Helper()
	return checkedPathIn(t.Context(), t, snap, path, allowed)
}

func checkedPathIn(ctx context.Context, t *testing.T, snap Snapshot, path string, allowed bool) Decision {
	t.Helper()
	r := req("files.read")
	r.Selector = sa.Selector{Template: fileOrigin, Definition: snap.Target.Definitions["config"], Path: path, Mode: "exact"}
	want := Denied
	if allowed {
		want = Permitted
	}
	d := status(t, snap, r, want)
	ctx = auth.WithUser(ctx, &auth.User{ID: alex})
	policy, visible := snap.FilePolicy(ctx, Server{Target: snap.Target}, false)
	if !visible || policy.Allows(r.Action, path) != allowed {
		t.Fatalf("agent policy disagrees with decision on %s, allowed=%v", path, allowed)
	}
	return d
}

func TestReapprovalRetainsOnlyReviewedCustomSelections(t *testing.T) {
	f := newPolicy(t)
	const base = "config"
	const folder = "config/public"
	const allowedFile = "config/public/server.txt"
	const heldFile = "config/public/restricted.txt"
	const otherFile = "config/private.txt"
	install := func(name, revision string) Target {
		x := target(name)
		x.Template = fileOrigin
		x.Definitions = map[string]string{"config": revision}
		return x
	}
	direct, inherited := install("direct", "v1"), install("inherited", "v1")
	inherited.Cluster, inherited.RegistrationUID = "us", "us-registration"
	narrow, disjoint := install("narrow", "v1"), install("disjoint", "v1")
	unknown := install("unknown", "v1")
	view := sa.Grant{Action: "server.view"}
	g := sa.Grant{Action: "files.read", TemplatePermission: &sa.PermissionReference{Template: fileOrigin, ID: "config", Definition: "v1"}}
	selected := func(path, mode string) sa.Grant {
		grant := g
		grant.Selectors = []sa.Selector{{Path: path, Mode: mode, Template: fileOrigin, Definition: "v1"}}
		return grant
	}
	f.saveMapping(f.nextMapping(fileMapping("v1", "files.read", base, "subtree"), 1))
	// A compact selection chooses the reviewed permission. Other assignments
	// explicitly narrow its selector, both directly and through inheritance.
	f.direct(direct, "", view, g)
	f.direct(narrow, "", view, selected(allowedFile, "exact"))
	f.direct(disjoint, "", view, selected(otherFile, "exact"))
	forged := g
	forged.TemplatePermission = &sa.PermissionReference{Template: fileOrigin, ID: "config", Definition: "unreviewed"}
	f.direct(unknown, "", view, forged)
	f.exec("INSERT INTO server_access_roles(id,name,grants) VALUES ('local-copy','Copy',?)", grantsJSON(t, []sa.Grant{view, selected(base, "subtree")}))
	f.binding(inherited, "scoped", "*", "", "local-copy")
	for _, srv := range []Target{direct, inherited} {
		checkedPath(t, f.snap(srv), otherFile, true)
		mask, err := json.Marshal(selected(heldFile, "exact").Selectors)
		if err != nil {
			t.Fatal(err)
		}
		f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
			VALUES(?,?,?,?,?,?,?,?,'files.read',?)`, srv.Name+"-hold", alex, srv.Cluster, srv.RegistrationUID, srv.Namespace, srv.NamespaceUID, srv.Name, srv.UID, string(mask))
	}
	for _, srv := range []*Target{&direct, &inherited, &narrow, &disjoint, &unknown} {
		srv.Definitions["config"] = "v2"
		checkedPath(t, f.snap(*srv), allowedFile, false)
	}
	after := f.nextMapping(fileMapping("v2", "files.read", folder, "subtree"), 2)
	for _, srv := range []Target{direct, inherited, narrow} {
		compare, err := PreparePublicationImpact(t.Context(), f.replica.DB, srv, after, supported())
		if err != nil {
			t.Fatal(err)
		}
		changes, err := compare(alex)
		if err != nil {
			t.Fatal(err)
		}
		want := folder
		if srv.UID == narrow.UID {
			want = allowedFile
		}
		if !slices.ContainsFunc(changes, func(c Change) bool {
			return c.After.Request.Action == "files.read" && c.After.Request.Selector.Path == want &&
				c.Before.Status == Denied && c.After.Status == Permitted && len(c.After.Grants) == 1 &&
				c.After.Grants[0].Definition == "v2" && c.After.Grants[0].Permission == "config"
		}) {
			t.Fatalf("missing reapproval gain on %s", srv.Name)
		}
		if srv.UID != narrow.UID && !slices.ContainsFunc(changes, func(c Change) bool {
			return c.After.Request.Action == "files.read" && c.After.Request.Selector.Path == heldFile &&
				c.After.Status == Denied && len(c.After.Grants) == 1 && len(c.After.Blocks) == 1
		}) {
			t.Fatalf("missing more specific Block on %s", srv.Name)
		}
	}
	f.saveMapping(after)
	for _, srv := range []Target{direct, inherited} {
		snap := f.snap(srv)
		d := checkedPath(t, snap, allowedFile, true)
		if len(d.Grants) != 1 || d.Grants[0].Definition != "v2" || d.Grants[0].Template != fileOrigin {
			t.Fatalf("incorrect reapproval source: %+v", d.Grants)
		}
		checkedPath(t, snap, otherFile, false)
		if blocked := checkedPath(t, snap, heldFile, false); len(blocked.Blocks) != 1 || len(blocked.Grants) != 1 {
			t.Fatal("original Block lost after narrowing")
		}
	}
	checkedPath(t, f.snap(narrow), allowedFile, true)
	checkedPath(t, f.snap(narrow), heldFile, false)
	checkedPath(t, f.snap(disjoint), allowedFile, false)
	checkedPath(t, f.snap(disjoint), otherFile, false)
	checkedPath(t, f.snap(unknown), allowedFile, false)
	if err := db.ValidateRoleGrants(t.Context(), f.replica.DB, nil, []sa.Grant{g}); !errors.Is(err, db.ErrAccessChange) {
		t.Fatal("a new selection used a stale definition", err)
	}
	// New implementation, same selector. Earlier reapprovals remain bounded.
	direct.Definitions["config"] = "v3"
	f.saveMapping(f.nextMapping(fileMapping("v3", "files.read", folder, "subtree"), 3))
	checkedPath(t, f.snap(direct), allowedFile, true)
	checkedPath(t, f.snap(inherited), allowedFile, false)
	checkedPath(t, f.snap(direct), heldFile, false)
	// A broader mapping needs a fresh custom grant, as does a new action.
	direct.Definitions["config"] = "v4"
	f.saveMapping(f.nextMapping(fileMapping("v4", "files.read", base, "subtree"), 4))
	checkedPath(t, f.snap(direct), allowedFile, false)
	checkedPath(t, f.snap(direct), otherFile, false)
	updated := g
	updated.TemplatePermission = &sa.PermissionReference{Template: fileOrigin, ID: "config", Definition: "v4"}
	f.exec("UPDATE server_access_memberships SET grants=? WHERE server_uid=?", grantsJSON(t, []sa.Grant{view, updated}), direct.UID)
	checkedPath(t, f.snap(direct), otherFile, true)
	direct.Definitions["config"] = "v5"
	f.saveMapping(f.nextMapping(fileMapping("v5", "files.stat", folder, "subtree"), 5))
	snap := f.snap(direct)
	checkedPath(t, snap, allowedFile, false)
	stat := req("files.stat")
	stat.Selector = sa.Selector{Path: allowedFile, Mode: "exact", Template: fileOrigin, Definition: "v5"}
	status(t, snap, stat, Denied)
}

func TestReapprovalCannotAcknowledgeUnreadableHistory(t *testing.T) {
	f := newPolicy(t)
	srv := target("unverified")
	srv.Template = fileOrigin
	srv.Definitions = map[string]string{"view": "v1"}
	srv.Departures = map[string]string{"view": "changed-while-offline"}
	srv.Unverified = map[string]bool{"view": true}
	candidate := sa.Candidate{Identity: fileOrigin, Permissions: []sa.PermissionDefinition{{ID: "view", Definition: "v1", Action: "server.view"}}}
	p := f.nextMapping(candidate, 1)
	f.direct(srv, "", sa.Grant{Action: "server.view", TemplatePermission: &sa.PermissionReference{Template: fileOrigin, ID: "view", Definition: "v1"}})
	preview, err := PreviewPublication(t.Context(), f.replica.DB, alex, srv, p)
	if err != nil {
		t.Fatal(err)
	}
	status(t, preview, req("server.view"), Denied)
	f.saveMapping(p, srv)
	status(t, f.snap(srv), req("server.view"), Denied)
	srv.Unverified = nil
	status(t, f.snap(srv), req("server.view"), Denied)
	f.saveMapping(f.nextMapping(candidate, 2), srv)
	status(t, f.snap(srv), req("server.view"), Permitted)
}

func TestPublicationRequiresUnambiguousOriginAndSelection(t *testing.T) {
	f := newPolicy(t)
	p, err := ReadPublication(t.Context(), f.replica.DB, fileOrigin)
	if err != nil {
		t.Fatal(err)
	}
	c := fileMapping("v1", "files.read", "data", "subtree")
	for _, change := range []PublicationChange{
		{Operation: "approve", ID: "config"}, {Operation: "reject", Base: "viewer"},
		{Operation: "withdraw", ID: "config"}, {Operation: "publish-permission", ID: "config", Base: "viewer"},
		{Operation: "reapprove", ID: "config", Base: "administrator"},
	} {
		if _, err := p.Propose(c, change, 1); !errors.Is(err, db.ErrAccessChange) {
			t.Fatalf("ambiguous action %+v accepted: %v", change, err)
		}
	}
	for _, invalid := range []sa.Candidate{
		fileMapping("v1", "files.read", "", ""),
		{Identity: fileOrigin, Permissions: []sa.PermissionDefinition{c.Permissions[0], c.Permissions[0]}},
	} {
		if _, err := p.Propose(invalid, PublicationChange{Operation: "approve"}, 1); !errors.Is(err, db.ErrAccessChange) {
			t.Fatal("ambiguous or empty selection accepted", err)
		}
	}
	for _, raw := range []string{
		`null`, `{}`, `{"identity":"another-panel"}`,
		`{"identity":"oci:example.test/game#verified","permissions":null}`,
	} {
		f.exec("INSERT INTO access_template_reviews(template_identity,policy) VALUES (?,?) ON CONFLICT(template_identity) DO UPDATE SET policy=excluded.policy", fileOrigin, raw)
		if _, err := ReadPublication(t.Context(), f.replica.DB, fileOrigin); err == nil {
			t.Fatal("malformed publication accepted")
		}
	}
}
