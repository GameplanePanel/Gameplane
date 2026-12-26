package access

import (
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestProjectedFileSelectorsRemainCanonicalAcrossAssignments(t *testing.T) {
	f := newPolicy(t)
	a := target("a")
	private := sa.Selector{Mode: "subtree", Path: "private"}
	visible := sa.Selector{Mode: "exact", Path: "notes"}
	paths := sa.Grant{Action: "files.read", Selectors: []sa.Selector{private, visible}}
	f.direct(a, "", sa.Grant{Action: "server.view"}, paths)
	f.exec("INSERT INTO server_access_roles(id,name,grants) VALUES('files','Files',?)", grantsJSON(t, []sa.Grant{paths}))
	f.binding(a, "inherited", "*", "", "files")
	for _, id := range []string{"one", "two"} {
		f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
			VALUES(?,?,'local','registration-a','games','namespace-a','files.read','[{"mode":"subtree","path":"private"}]')`, id, alex)
	}
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	p, ok := f.snap(a).FilePolicy(ctx, Server{Target: a}, false)
	if !ok || !slices.Equal(p.Allow["files.read"], []sa.Selector{visible, private}) ||
		!slices.Equal(p.Block["files.read"], []sa.Selector{private}) || p.Allows("files.read", "private/file") {
		t.Fatalf("unexpected projection %+v", p)
	}
	if _, err := p.Encode(); err != nil {
		t.Fatalf("cannot send projected policy to the agent: %v", err)
	}
}

func TestFilePolicyCredentialAndLiveTarget(t *testing.T) {
	f := newPolicy(t)
	a := target("a")
	srv := Server{Target: a}
	sel := sa.Selector{Path: "maps/event", Mode: "subtree"}
	f.direct(a, "", sa.Grant{Action: "server.view"}, sa.Grant{Action: "files.list", Selectors: []sa.Selector{sel}}, sa.Grant{Action: "files.stat", Selectors: []sa.Selector{{Path: "notes", Mode: "exact"}}})
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	p, ok := f.snap(a).FilePolicy(ctx, srv, false)
	if !ok || !p.Reachable("files.list", ".") || p.Reachable("files.list", "maps/sibling") || !p.Allows("files.stat", "notes") || p.Allows("files.read", "notes") {
		t.Fatalf("file decisions %+v", p)
	}
	for _, replace := range []func(*Target){
		func(t *Target) { t.Cluster = "other" },
		func(t *Target) { t.RegistrationUID += "-new" },
		func(t *Target) { t.Namespace = "other" },
		func(t *Target) { t.NamespaceUID += "-new" },
		func(t *Target) { t.Name += "-new" },
		func(t *Target) { t.UID += "-new" },
		func(t *Target) { t.OwnerID++ },
		func(t *Target) { t.Template += "-new" },
	} {
		changed := a
		replace(&changed)
		if _, ok := f.snap(a).FilePolicy(ctx, Server{Target: changed}, false); ok {
			t.Fatalf("policy crossed a target change: %+v", changed)
		}
	}
	sftp := auth.WithSFTPCaller(ctx, auth.SFTPCaller{SessionID: 1, Cluster: a.Cluster})
	if _, ok := f.snap(a).FilePolicy(sftp, srv, true); ok {
		t.Fatal("credential alone permitted SFTP")
	}
	before := f.snap(a)
	f.exec("INSERT INTO server_access_roles(id,name,grants) VALUES('connect','SFTP',?)", grantsJSON(t, []sa.Grant{{Action: "sftp.connect"}}))
	f.binding(a, "transport", "*", "", "connect")
	if _, ok := f.snap(a).FilePolicy(sftp, srv, true); !ok {
		t.Fatal("direct paths with live inherited transport denied")
	}
	requests := []Request{
		{Action: "sftp.connect", Operation: Projection("sftp.connect")},
		{Action: "files.stat", Selector: sa.Selector{Mode: "exact", Path: "notes"}, Operation: Projection("files.stat")},
		{Action: "files.stat", Selector: sa.Selector{Mode: "exact", Path: "sibling"}, Operation: Projection("files.stat")},
	}
	preview := Preview(before, f.snap(a), requests, srv.Gates(ctx))
	if preview[0].Before.Status == Permitted || preview[0].After.Status != Permitted || preview[1].After.Status != Permitted || preview[2].After.Status == Permitted {
		t.Fatalf("file and transport preview disagree with UID policy: %+v", preview)
	}
	if _, ok := f.snap(a).FilePolicy(auth.WithSFTPCaller(ctx, auth.SFTPCaller{SessionID: 1, Cluster: "elsewhere"}), srv, true); ok {
		t.Fatal("session used outside its cluster")
	}
	if p, ok := f.snap(a).FilePolicy(auth.WithMCPToken(ctx, 1), srv, false); ok && p.Reachable("files.stat", ".") {
		t.Fatal("MCP credential read files")
	}
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors) VALUES('transport',?,'local','registration-a','games','namespace-a','sftp.connect','[]')`, alex)
	if _, ok := f.snap(a).FilePolicy(sftp, srv, true); ok {
		t.Fatal("new Block did not revoke open transport on revalidation")
	}
	if p, ok := f.snap(a).FilePolicy(ctx, srv, false); !ok || !p.Allows("files.stat", "notes") {
		t.Fatal("SFTP Block closed dashboard")
	}
	replacement := a
	replacement.UID = "new"
	if p, ok := f.snap(replacement).FilePolicy(ctx, Server{Target: replacement}, false); ok && p.Allows("files.stat", "notes") {
		t.Fatal("direct access followed a replacement")
	}
}
