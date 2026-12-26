package files

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
)

// scopedVolume keeps one real mount for the entire transfer. Each request
// ends before the next one starts, as it does over the gateway.
type scopedVolume struct {
	root string
	r    http.Handler
	sa.FilePolicy
}

func newScopedVolume(t *testing.T, opts ...Option) *scopedVolume {
	t.Helper()
	root := t.TempDir()
	r := chi.NewRouter()
	r.Route("/v1/targets/{uid}", func(r chi.Router) { Mount(r, root, opts...) })
	p := effectPolicy("read", "blocked")
	p.Allow["files.stat"] = p.Allow["files.list"]
	p.Block = nil
	p.EditOwner = strings.Repeat("a", 64)
	return &scopedVolume{root, r, p}
}

func (v *scopedVolume) call(t *testing.T, method, endpoint, body string, want int) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, method, "/v1/targets/one/scoped/files/"+endpoint, strings.NewReader(body))
	header, err := v.Encode()
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(sa.FilePolicyHeader, header)
	rec := httptest.NewRecorder()
	v.r.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s: got %d %q, want %d", method, endpoint, rec.Code, rec.Body, want)
	}
	return rec.Body.String()
}

func (v *scopedVolume) edit(t *testing.T, name string) string {
	t.Helper()
	path := "?path=" + name
	body := v.call(t, "POST", "editopen"+path+"&keep=true", "", http.StatusOK)
	var edit struct{ ID string }
	if err := json.Unmarshal([]byte(body), &edit); err != nil || edit.ID == "" {
		t.Fatalf("editopen: %q, %v", body, err)
	}
	return path + "&id=" + edit.ID
}

func TestScopedEditSessionBindsCredentialPathAndPolicy(t *testing.T) {
	v := newScopedVolume(t)
	name := filepath.Join(v.root, "save")
	put(t, name, "abc")
	key := v.edit(t, "save")
	read := "editread" + key + "&offset=0&length=8"
	if got := v.call(t, "GET", read, "", 200); got != "abc" {
		t.Fatalf("initial bytes %q", got)
	}
	v.call(t, "PUT", "editwrite"+key+"&offset=1", "XY", 204)
	v.call(t, "POST", "edittruncate"+key+"&size=2", "", 204)
	v.call(t, "POST", "editsync"+key, "", 204)
	if body := v.call(t, "GET", "editstat"+key, "", 200); !strings.Contains(body, `"size":2`) {
		t.Fatalf("size: %s", body)
	}
	v.call(t, "GET", strings.Replace(read, "save", "other", 1), "", 404)
	v.EditOwner = strings.Repeat("b", 64)
	v.call(t, "GET", read, "", 404)
	v.call(t, "POST", "editcommit"+key, "", 404)
	v.call(t, "DELETE", "editabort"+key, "", 404)
	v.EditOwner = ""
	v.call(t, "GET", read, "", 403)
	v.EditOwner = strings.Repeat("a", 64)
	v.Block = map[string][]sa.Selector{"files.download": {{Path: "save", Mode: "exact"}}}
	v.call(t, "GET", read, "", 403)
	// A Block on replacement must not let the create half of the open
	// permission authorize publication of an existing file.
	v.Block = map[string][]sa.Selector{"files.write": {{Path: "save", Mode: "exact"}}}
	v.call(t, "POST", "editcommit"+key, "", 404)
	if raw, err := os.ReadFile(name); err != nil || string(raw) != "abc" {
		t.Fatalf("premature commit: %q, %v", raw, err)
	}
	v.Block = nil
	if got := v.call(t, "GET", read, "", 200); got != "aX" {
		t.Fatalf("edited bytes %q", got)
	}
	v.call(t, "POST", "editcommit"+key, "", 204)
	v.call(t, "GET", read, "", 404)
	if raw, err := os.ReadFile(name); err != nil || string(raw) != "aX" {
		t.Fatalf("commit: %q, %v", raw, err)
	}
}

func TestScopedEditFailureCannotCommit(t *testing.T) {
	for _, tc := range []struct {
		method, route, query string
		code                 int
	}{
		{"PUT", "editwrite", "&offset=bad", 400},
		{"PUT", "editwrite", "&offset=5", 413},
		{"POST", "edittruncate", "&size=-1", 400},
		{"POST", "edittruncate", "&size=6", 413},
	} {
		t.Run(tc.query, func(t *testing.T) {
			v := newScopedVolume(t, WithMaxUploadBytes(5))
			put(t, filepath.Join(v.root, "save"), "abc")
			key := v.edit(t, "save")
			v.call(t, "PUT", "editwrite"+key+"&offset=0", "new", 204)
			v.call(t, tc.method, tc.route+key+tc.query, "x", tc.code)
			v.call(t, "POST", "editcommit"+key, "", 409)
			if raw, err := os.ReadFile(filepath.Join(v.root, "save")); err != nil || string(raw) != "abc" || len(esTempFiles(t, v.root)) != 0 {
				t.Fatalf("failed edit published or left temporary data: %q, %v", raw, err)
			}
		})
	}
}

func TestScopedEditOpenPinsExistenceAndReturnsCopiedLength(t *testing.T) {
	v := newScopedVolume(t)
	for _, keep := range []string{"true", "false"} {
		v.call(t, "POST", "editopen?path=missing&existing=true&keep="+keep, "", 404)
	}
	v.call(t, "POST", "editopen?path=missing&existing=true&excl=true", "", 403)
	put(t, filepath.Join(v.root, "existing"), "already")
	v.call(t, "POST", "editopen?path=existing&excl=true", "", 409)
	for _, tc := range []struct {
		name, options string
		length        int64
	}{
		{"existing", "existing=true&keep=true", 7},
		{"existing", "existing=true&keep=false", 0},
		{"new", "excl=true", 0},
		{"missing", "keep=true", 0},
	} {
		raw := v.call(t, "POST", "editopen?path="+tc.name+"&"+tc.options, "", 200)
		var edit struct {
			ID   string
			Size *int64
		}
		if err := json.Unmarshal([]byte(raw), &edit); err != nil || edit.ID == "" || edit.Size == nil || *edit.Size != tc.length {
			t.Fatalf("missing or incorrect copied length for %+v: %s, %v", tc, raw, err)
		}
		v.call(t, "DELETE", "editabort?path="+tc.name+"&id="+edit.ID, "", 204)
	}
}

func TestScopedEditRejectsMovedParent(t *testing.T) {
	v := newScopedVolume(t)
	from, to := filepath.Join(v.root, "public"), filepath.Join(v.root, "private")
	put(t, filepath.Join(from, "file"), "original")
	v.Block = map[string][]sa.Selector{"files.write": {{Path: "private", Mode: "subtree"}}}
	key := v.edit(t, "public/file")
	v.call(t, "PUT", "editwrite"+key+"&offset=0", "new", 204)
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(from, "file"), "replacement")
	v.call(t, "POST", "editcommit"+key, "", 403)
	for parent, want := range map[string]string{from: "replacement", to: "original"} {
		if raw, err := os.ReadFile(filepath.Join(parent, "file")); err != nil || string(raw) != want || len(esTempFiles(t, parent)) != 0 {
			t.Fatalf("moved parent %s: %q, %v", parent, raw, err)
		}
	}
}

func TestScopedEditRejectsReplacedNames(t *testing.T) {
	for _, name := range []string{"destination", "staged"} {
		t.Run(name, func(t *testing.T) {
			v := newScopedVolume(t)
			original := filepath.Join(v.root, "file")
			put(t, original, "original")
			put(t, filepath.Join(v.root, "private"), "protected")
			v.Block = map[string][]sa.Selector{"files.write": {{Path: "private", Mode: "exact"}}}
			key := v.edit(t, "file")
			v.call(t, "PUT", "editwrite"+key+"&offset=0", "modified", 204)
			want := http.StatusConflict
			if name == "staged" {
				temp := esTempFiles(t, v.root)
				if len(temp) != 1 {
					t.Fatalf("staged files %v", temp)
				}
				swapForSymlink(t, filepath.Join(v.root, temp[0]), "private")
				want = http.StatusForbidden
			} else {
				swapForSymlink(t, original, "private")
				original += ".moved"
			}
			v.call(t, "POST", "editcommit"+key, "", want)
			for path, contents := range map[string]string{original: "original", filepath.Join(v.root, "private"): "protected"} {
				if raw, err := os.ReadFile(path); err != nil || string(raw) != contents {
					t.Fatalf("replacement changed %s: %q, %v", path, raw, err)
				}
			}
		})
	}
}

func TestScopedStreamRefusesMismatchedBody(t *testing.T) {
	v := newScopedVolume(t)
	path := filepath.Join(v.root, "file")
	put(t, path, "original")
	header, err := v.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for length, want := range map[int64]int{1: http.StatusRequestEntityTooLarge, 5: http.StatusBadRequest} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/v1/targets/one/scoped/files/stream?path=file&offset=1", strings.NewReader("new"))
		req.Header.Set(sa.FilePolicyHeader, header)
		req.ContentLength = length
		rec := httptest.NewRecorder()
		v.r.ServeHTTP(rec, req)
		if raw, err := os.ReadFile(path); err != nil || string(raw) != "original" || rec.Code != want {
			t.Fatalf("length %d: got %d and %q, err %v", length, rec.Code, raw, err)
		}
	}
}

func TestScopedEditCreateAndGroup(t *testing.T) {
	v := newScopedVolume(t, WithSharedGroup(os.Getgid()))
	delete(v.Allow, "files.write")
	v.call(t, "POST", "mkdir?path=created", "", 204)
	key := v.edit(t, "created/.new")
	v.call(t, "PUT", "editwrite"+key+"&offset=0", "ok", 204)
	v.call(t, "POST", "editcommit"+key, "", 204)
	v.call(t, "POST", "editopen?path=created/.new&keep=true", "", 403)
	v.call(t, "DELETE", "editabort"+v.edit(t, "created/discard"), "", 204)
	for path, mode := range map[string]os.FileMode{"created": sharedDirMode, "created/.new": sharedFileMode} {
		st, err := os.Stat(filepath.Join(v.root, path))
		if err != nil || st.Mode().Perm() != mode {
			t.Fatalf("shared group %s: %v, %v", path, st, err)
		}
		var entry Entry
		raw := v.call(t, "GET", "stat?path="+path, "", 200)
		if err := json.Unmarshal([]byte(raw), &entry); err != nil || int(entry.UID) != os.Getuid() || int(entry.GID) != os.Getgid() {
			t.Fatalf("scoped identity %s: %s, %v", path, raw, err)
		}
	}
}

func TestScopedDirectoryWalkBatchesAndDepth(t *testing.T) {
	v := newScopedVolume(t)
	v.call(t, "POST", "mkdir?path="+strings.Repeat("a/", maxFileDepth)+"end", "", 413)
	if _, err := os.Stat(filepath.Join(v.root, "a")); !os.IsNotExist(err) {
		t.Fatalf("oversized path created parents: %v", err)
	}
	for i := range 300 {
		put(t, filepath.Join(v.root, "world", fmt.Sprintf(".file-%03d", i)), "data")
	}
	v.Block = map[string][]sa.Selector{"files.read": {{Path: "world/.file-299", Mode: "exact"}}}
	v.call(t, "DELETE", "delete?path=world&recursive=true", "", 403)
	if entries, err := os.ReadDir(filepath.Join(v.root, "world")); err != nil || len(entries) != 300 {
		t.Fatalf("preflight left %d files, err %v", len(entries), err)
	}
	v.Block = nil
	v.call(t, "DELETE", "delete?path=world&recursive=true", "", 204)
}

func TestScopedRenameBoundsEveryDestinationChild(t *testing.T) {
	v := newScopedVolume(t)
	source := filepath.Join(v.root, "src", "leaf")
	put(t, source, "original")
	parent := strings.Repeat("p/", maxFileDepth-2)
	if err := os.MkdirAll(filepath.Join(v.root, parent, "more"), 0o700); err != nil {
		t.Fatal(err)
	}
	move := func(to string, want int) {
		t.Helper()
		v.call(t, http.MethodPost, "rename", fmt.Sprintf(`{"from":"src","to":%q}`, to), want)
	}
	// The top-level name fits but its child would be one level too deep.
	tooDeep := parent + "more/dst"
	move(tooDeep, http.StatusRequestEntityTooLarge)
	if data, err := os.ReadFile(source); err != nil || string(data) != "original" {
		t.Fatalf("denied move changed its source: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(v.root, tooDeep)); !os.IsNotExist(err) {
		t.Fatalf("denied move created a destination: %v", err)
	}
	move(parent+"dst", http.StatusNoContent)
	if data, err := os.ReadFile(filepath.Join(v.root, parent, "dst", "leaf")); err != nil || string(data) != "original" {
		t.Fatalf("move at the depth boundary: %q, %v", data, err)
	}
	v.call(t, http.MethodDelete, "delete?path=p&recursive=true", "", http.StatusNoContent)
}

func TestScopedDeepSourceIsRejectedBeforeMutation(t *testing.T) {
	v := newScopedVolume(t)
	leaf := filepath.Join(v.root, strings.Repeat("p/", maxFileDepth), "leaf")
	put(t, leaf, "original")
	v.call(t, http.MethodDelete, "delete?path=p&recursive=true", "", http.StatusRequestEntityTooLarge)
	v.call(t, http.MethodPost, "rename", `{"from":"p","to":"dst"}`, http.StatusRequestEntityTooLarge)
	if data, err := os.ReadFile(leaf); err != nil || string(data) != "original" {
		t.Fatalf("deep source changed: %q, %v", data, err)
	}
}
