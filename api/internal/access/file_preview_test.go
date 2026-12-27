package access

import (
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestFileIntentPickerRequiresCommonImmediateChild(t *testing.T) {
	p := sa.FilePolicy{UID: "server", Allow: map[string][]sa.Selector{}, Block: map[string][]sa.Selector{}}
	request := Request{Action: "files.upload", Operation: Projection("files.upload"), Selector: sa.Selector{Path: "mods", Mode: "exact"}}
	existing := sa.Selector{Path: "mods/one", Mode: "exact"}
	for _, verb := range []string{"upload", "write", "read"} {
		p.Allow["files."+verb] = []sa.Selector{existing}
	}
	if d := FileIntent(p, request, "browse-targets"); d.Status != Permitted {
		t.Fatal("overwrite-only picker", d)
	}
	p.Allow["files.read"] = []sa.Selector{{Path: "mods/two", Mode: "exact"}}
	if d := FileIntent(p, request, "browse-targets"); d.Status != Denied {
		t.Fatal("disjoint existing files", d)
	}
	for _, key := range []string{"upload", "list", "create"} {
		p.Allow["files."+key] = []sa.Selector{{Path: ".", Mode: "subtree"}}
	}
	p.Block["files.create"] = []sa.Selector{{Path: "mods/one", Mode: "exact"}}
	if d := FileIntent(p, request, "browse-targets"); d.Status != Permitted {
		t.Fatal("another file can be created", d)
	}
	p.Block["files.create"] = []sa.Selector{{Path: "mods", Mode: "subtree"}}
	if d := FileIntent(p, request, "browse-targets"); d.Status != Denied {
		t.Fatal("blocked folder", d)
	}
}

func TestFileIntentUsesExactEntryAndDescendantPrerequisites(t *testing.T) {
	p := sa.FilePolicy{UID: "server", Allow: map[string][]sa.Selector{}, Block: map[string][]sa.Selector{}}
	for _, action := range []string{"list", "read", "stat", "write", "delete", "archiveDownload", "download", "mkdir"} {
		p.Allow["files."+action] = []sa.Selector{{Path: "world", Mode: "subtree"}}
	}
	p.Block["files.read"] = []sa.Selector{{Path: "world/private", Mode: "subtree"}}
	for _, tc := range []struct{ action, path, kind, want string }{
		{"list", ".", "directory", Permitted}, {"read", "world/config", "file", Permitted},
		{"read", "world", "directory", Denied}, {"read", "world/config", "new", Denied},
		{"stat", "world", "directory", Permitted}, {"stat", "world/config", "file", Permitted},
		{"stat", "world/config", "unknown", Denied}, {"stat", "world/config", "new", Denied},
		{"write", "world/config", "file", Permitted}, {"write", "world/private/config", "file", Denied},
		{"archiveDownload", "world", "directory", Unavailable}, {"delete", "world", "directory", Unavailable},
		{"delete", "world/config", "file", Permitted}, {"mkdir", "world/new", "new", Permitted},
		{"create", "world/new", "new", Denied}, {"mkdir", "sibling/new", "new", Denied},
		{"write", "world/new", "new", Denied},
	} {
		req := Request{Action: "files." + tc.action, Selector: sa.Selector{Path: tc.path, Mode: "exact"}, Operation: Projection("files." + tc.action)}
		if got := FileIntent(p, req, tc.kind); got.Status != tc.want {
			t.Fatalf("%s %s %s: %s", tc.action, tc.path, tc.kind, got.Status)
		}
	}
}

func TestFileIntentChecksTransportBeforeApplyingFileKind(t *testing.T) {
	one := sa.Selector{Path: "world/save", Mode: "exact"}
	p := sa.FilePolicy{UID: "server", Allow: map[string][]sa.Selector{}}
	for _, action := range []string{"stat", "read", "download", "write", "upload"} {
		p.Allow["files."+action] = []sa.Selector{one}
	}
	check := func(action, operation, want string) {
		t.Helper()
		req := Request{Action: "files." + action, Selector: one, Operation: sa.Operation{Transport: "HTTP", Name: operation}}
		if got := FileIntent(p, req, "file"); got.Status != want {
			t.Fatalf("%s for %s: %s, want %s", operation, action, got.Status, want)
		}
	}
	check("upload", "PUT /servers/{name}/files/stream", Permitted)
	check("write", "POST /servers/{name}/files/write", Permitted)
	check("write", "POST /servers/{name}/files/setattr", Unavailable)
	check("read", "POST /servers/{name}/files/chown", Unavailable)
	check("download", "POST /servers/{name}/files/link", Unavailable)
	check("read", "GET /servers/{name}/files/editread", Unavailable)
	check("stat", "GET /servers/{name}/files/stat", Permitted)
	for _, endpoint := range []string{"statfs", "readlink"} {
		op := "GET /servers/{name}/files/" + endpoint
		p.Allow["files.stat"] = []sa.Selector{one}
		check("stat", op, Denied)
		p.Allow["files.stat"] = []sa.Selector{{Path: ".", Mode: "subtree"}}
		check("stat", op, Permitted)
		p.Block = map[string][]sa.Selector{"files.stat": {{Path: "sibling", Mode: "exact"}}}
		check("stat", op, Denied)
		p.Block = nil
	}
}
