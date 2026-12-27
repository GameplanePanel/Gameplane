package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func installedCommandFixture() (Server, Snapshot, Request) {
	srv := Server{
		Target: target("game"), image: "image", dataRoot: "/data", templateUID: "t", moduleUID: "m",
		templateSpec: map[string]any{
			"game": "cs2",
			"rcon": map[string]any{"protocol": "source"},
			"capabilities": map[string]any{"actions": []any{
				map[string]any{"id": "pause", "command": "mp_pause_match"},
			}},
		},
	}
	srv.Candidate.Identity = "installation:local/t"
	srv.Target.Template = srv.Candidate.Identity
	snap := Snapshot{enabled: true, PrimaryAdmin: true, UserID: 1, Target: srv.Target}
	req := srv.Request("actions.run", sa.Selector{ActionID: "pause"}, Projection("actions.run"))
	return srv, snap, req
}

func TestInstalledCommandRequiresConsoleOrSeparateAuthority(t *testing.T) {
	srv, snap, req := installedCommandFixture()
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	if req.Selector.Definition == "" || snap.reviewedCommand(req.Selector) {
		t.Fatal("fixture must have an exact command without a separate approval")
	}
	if d := snap.Decide(req, srv.Gates(ctx)); d.Status != Permitted {
		t.Fatalf("primary administrator could not run the installed command: %+v", d)
	}
	if d := snap.Decide(req, srv.Gates(t.Context())); d.Status == Permitted {
		t.Error("missing caller credentials allowed the command")
	}
	if snap.commandAuthorized(nil, req.Selector) {
		t.Error("installation authority requires the resolved server")
	}
	for _, id := range []string{"server.view", "actions.run"} {
		t.Run(id, func(t *testing.T) {
			blocked := snap
			blocked.blocks = []block{{action: id}}
			if d := blocked.Decide(req, srv.Gates(ctx)); d.Status == Permitted {
				t.Errorf("installation bypassed a %s Block", id)
			}
			gates := srv.Gates(ctx)
			credential := gates.Credential
			gates.Credential = func(r Request) bool {
				return r.Action != id && (credential == nil || credential(r))
			}
			if d := snap.Decide(req, gates); d.Status == Permitted {
				t.Errorf("installation bypassed the credential restriction on %s", id)
			}
		})
	}
	for _, owner := range []bool{false, true} {
		delegate := snap
		delegate.PrimaryAdmin = false
		delegate.fleet = []fleetGrant{{key: "servers:write"}, {key: "servers:read"}}
		if owner {
			delegate.Target.OwnerID = 1
			srv.Target.OwnerID = 1
		}
		if delegate.commandAuthorized(&srv, req.Selector) {
			t.Errorf("fleet writer inherited installation authority, owner=%v", owner)
		}
		// Ownership supplies console authority independently of fleet write.
		// A console Block leaves this unreviewed command unavailable.
		d := delegate.Decide(req, srv.Gates(ctx))
		if (d.Status == Permitted) != owner || d.ConsoleShortcut != owner {
			t.Errorf("owner=%v, console shortcut decision: %+v", owner, d)
		}
		delegate.blocks = []block{{action: "console.send"}}
		if delegate.Decide(req, srv.Gates(ctx)).Status == Permitted {
			t.Errorf("fleet writer bypassed console Block, owner=%v", owner)
		}
	}
}

func TestInstalledCommandBindsCurrentServerAndDefinition(t *testing.T) {
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	for _, tc := range []struct {
		name   string
		change func(*Server)
	}{
		{"manual copy", func(s *Server) { s.moduleUID = "" }},
		{"missing template UID", func(s *Server) { s.templateUID = "" }},
		{"missing proof", func(s *Server) { s.Candidate.Identity = "" }},
		{"different proof", func(s *Server) { s.Candidate.Identity = "installation:local/other" }},
		{"cluster", func(s *Server) { s.Target.Cluster = "remote" }},
		{"registration", func(s *Server) { s.Target.RegistrationUID = "other-registration" }},
		{"namespace", func(s *Server) { s.Target.Namespace = "other" }},
		{"namespace UID", func(s *Server) { s.Target.NamespaceUID = "other-namespace" }},
		{"name", func(s *Server) { s.Target.Name = "other" }},
		{"server UID", func(s *Server) { s.Target.UID = "other-uid" }},
		{"template", func(s *Server) { s.Target.Template = "other" }},
		{"removed command", func(s *Server) { delete(s.templateSpec, "capabilities") }},
		{"changed command", func(s *Server) {
			s.templateSpec["capabilities"] = map[string]any{"actions": []any{
				map[string]any{"id": "pause", "command": "mp_unpause_match"},
			}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, snap, req := installedCommandFixture()
			tc.change(&srv)
			if snap.commandAuthorized(&srv, req.Selector) || snap.Decide(req, srv.Gates(ctx)).Status == Permitted {
				t.Error("stale installation authority remained usable")
			}
		})
	}
	srv, snap, req := installedCommandFixture()
	for _, sel := range []sa.Selector{
		{ActionID: "pause"},
		{Definition: req.Selector.Definition},
		{ActionID: "other", Definition: req.Selector.Definition},
		{ActionID: "pause", Definition: "stale"},
	} {
		stale := req
		stale.Selector = sel
		if snap.commandAuthorized(&srv, sel) || snap.Decide(stale, srv.Gates(ctx)).Status == Permitted {
			t.Errorf("accepted a stale or incomplete selector: %+v", sel)
		}
	}
}

func TestInstalledCommandRechecksModuleController(t *testing.T) {
	srv, _, _ := installedCommandFixture()
	controller := true
	owner := metav1.OwnerReference{
		APIVersion: "gameplane.local/v1alpha1", Kind: "Module", Name: "cs2", UID: "m", Controller: &controller,
	}
	tmpl := &unstructured.Unstructured{Object: map[string]any{"spec": srv.templateSpec}}
	tmpl.SetName("cs2")
	tmpl.SetUID("t")
	tmpl.SetOwnerReferences([]metav1.OwnerReference{owner})
	if kube.InstalledModuleUID(tmpl) != "m" || !srv.SameCommand(tmpl, "pause") {
		t.Fatal("matching installed Module command was rejected")
	}
	if kube.InstalledModuleUID(nil) != "" || srv.SameCommand(nil, "pause") {
		t.Fatal("missing template retained installation authority")
	}
	editedOwner := func(edit func(*metav1.OwnerReference)) func(*unstructured.Unstructured) {
		return func(obj *unstructured.Unstructured) {
			ref := owner
			edit(&ref)
			obj.SetOwnerReferences([]metav1.OwnerReference{ref})
		}
	}
	for _, tc := range []struct {
		name   string
		module string
		edit   func(*unstructured.Unstructured)
	}{
		{"no template UID", "", func(o *unstructured.Unstructured) { o.SetUID("") }},
		{"replaced template", "m", func(o *unstructured.Unstructured) { o.SetUID("replacement") }},
		{"deleting template", "", func(o *unstructured.Unstructured) { now := metav1.Now(); o.SetDeletionTimestamp(&now) }},
		{"manual copy", "", func(o *unstructured.Unstructured) { o.SetOwnerReferences(nil) }},
		{"multiple owners", "", func(o *unstructured.Unstructured) {
			o.SetOwnerReferences([]metav1.OwnerReference{owner, {Kind: "Other", Name: "other", UID: "other"}})
		}},
		{"no controller", "", editedOwner(func(r *metav1.OwnerReference) { r.Controller = nil })},
		{"non-controller owner", "", editedOwner(func(r *metav1.OwnerReference) { no := false; r.Controller = &no })},
		{"wrong kind", "", editedOwner(func(r *metav1.OwnerReference) { r.Kind = "Other" })},
		{"wrong API", "", editedOwner(func(r *metav1.OwnerReference) { r.APIVersion = "other/v1alpha1" })},
		{"unnamed owner", "", editedOwner(func(r *metav1.OwnerReference) { r.Name = "" })},
		{"missing owner UID", "", editedOwner(func(r *metav1.OwnerReference) { r.UID = "" })},
		{"replaced Module", "new", editedOwner(func(r *metav1.OwnerReference) { r.UID = "new" })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := tmpl.DeepCopy()
			tc.edit(current)
			if got := kube.InstalledModuleUID(current); got != tc.module {
				t.Errorf("installed Module UID %q, want %q", got, tc.module)
			}
			if srv.SameCommand(current, "pause") {
				t.Error("stale installation survived the final command check")
			}
		})
	}
}
