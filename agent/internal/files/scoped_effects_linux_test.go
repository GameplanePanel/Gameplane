package files

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
)

func effectPolicy(block, name string) sa.FilePolicy {
	p := sa.FilePolicy{
		UID:   "one",
		Allow: map[string][]sa.Selector{},
		Block: map[string][]sa.Selector{"files." + block: {{Mode: "exact", Path: name}}},
	}
	for _, verb := range strings.Fields("list read download create write mkdir rename delete upload archiveCreate archiveDownload") {
		p.Allow["files."+verb] = []sa.Selector{{Mode: "subtree", Path: "."}}
	}
	return p
}

func scopedRequest(t *testing.T, root string, p sa.FilePolicy, method, target string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	r.Route("/v1/targets/{uid}", func(r chi.Router) { Mount(r, root) })
	header, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, "/v1/targets/one/scoped/files/"+target, body)
	req.Header.Set(sa.FilePolicyHeader, header)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestScopedDeniedOperationLeavesNoParents(t *testing.T) {
	for _, tc := range []struct {
		method, target, block, path string
	}{
		{"POST", "write?path=a/b/new", "create", "a/b/new"},
		{"PUT", "stream?path=a/b/new", "create", "a/b/new"},
		{"PUT", "stream?path=a/b/new&offset=1", "write", "a/b/new"},
		{"POST", "create?path=a/b/new", "mkdir", "a/b"},
		{"POST", "write?path=a/b/new", "list", "a/b"},
		{"PUT", "stream?path=a/b/new", "mkdir", "a/b"},
		{"POST", "archive?path=src&dest=a/b/new.zip", "list", "a/b"},
		{"POST", "archive?path=src&dest=a/b/new.zip", "read", "src/private"},
		{"POST", "archive?path=src&dest=a/b/new.zip", "read", "src"},
		{"GET", "archive?path=src", "download", "src"},
	} {
		t.Run(tc.target+"-"+tc.block+"-"+tc.path, func(t *testing.T) {
			root := t.TempDir()
			put(t, filepath.Join(root, "src", "private"), "contents")
			rec := scopedRequest(t, root, effectPolicy(tc.block, tc.path), tc.method, tc.target, strings.NewReader("new"), "")
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status %d, expected forbidden", rec.Code)
			}
			if _, err := os.Stat(filepath.Join(root, "a")); !os.IsNotExist(err) {
				t.Fatalf("denied request left a destination directory, stat error %v", err)
			}
		})
	}
}

func TestScopedMultipartRejectsLateSymlinkBeforePublishing(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink("first", filepath.Join(root, "last")); err != nil {
		t.Fatal(err)
	}
	checkLateUploadDenial(t, root)
}

func TestScopedMultipartRejectsLateHardLinkBeforePublishing(t *testing.T) {
	root := t.TempDir()
	private := filepath.Join(root, "private")
	put(t, private, "protected")
	if err := os.Link(private, filepath.Join(root, "last")); err != nil {
		t.Fatal(err)
	}
	checkLateUploadDenial(t, root)
}

func checkLateUploadDenial(t *testing.T, root string) {
	t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	for _, name := range []string{"first", "last"} {
		part, err := m.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, "new"); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	rec := scopedRequest(t, root, effectPolicy("read", "private"), "POST", "upload?path=/", &body, m.FormDataContentType())
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d, expected forbidden", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(root, "first")); !os.IsNotExist(err) {
		t.Fatalf("denied upload published its first file, stat error %v", err)
	}
}

func TestScopedRemovalBindsEntryType(t *testing.T) {
	for _, q := range []string{"", "&type=file"} {
		t.Run("delete"+q, func(t *testing.T) {
			p := effectPolicy("read", "item")
			h := &handler{root: filepath.Clean(t.TempDir()), policy: &p, ctx: t.Context()}
			item := filepath.Join(h.root, "item")
			if err := os.Mkdir(item, 0o700); err != nil {
				t.Fatal(err)
			}
			raceAt(t, h, "remove", "", "item", 1, func() {
				if err := os.Remove(item); err != nil {
					t.Fatal(err)
				}
				put(t, item, "replacement")
			})
			rec := serve(t, h.del, http.MethodDelete, "/files/delete?path=item"+q, nil)
			if rec.Code < 400 {
				t.Fatalf("removed a file without read permission, status %d", rec.Code)
			}
			if got, err := os.ReadFile(item); err != nil || string(got) != "replacement" {
				t.Fatalf("unexpected replacement contents %q, err %v", got, err)
			}
		})
	}
}

func TestScopedRenameRechecksDirectoryCoverage(t *testing.T) {
	p := effectPolicy("mkdir", "moved/new-child")
	h := &handler{root: filepath.Clean(t.TempDir()), policy: &p, ctx: t.Context()}
	item := filepath.Join(h.root, "item")
	put(t, item, "original")
	raceAt(t, h, "commit", "", "moved", 1, func() {
		if err := os.Remove(item); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(item, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	if err := h.renamePath([]string{"item"}, []string{"moved"}, false); err == nil {
		t.Fatal("moved a replacement directory despite a descendant Block")
	}
	if info, err := os.Stat(item); err != nil || !info.IsDir() {
		t.Fatalf("replacement directory changed, stat error %v", err)
	}
}

func TestScopedMoveChecksDescendantEffects(t *testing.T) {
	for _, tc := range []struct{ action, path string }{
		{"rename", "src/sub/file"}, {"delete", "src/sub/file"}, {"read", "src/sub/file"},
		{"list", "src/sub"}, {"mkdir", "dest/sub"}, {"list", "dest/sub"},
		{"create", "dest/sub/file"}, {"rename", "dest/sub/file"},
	} {
		t.Run(tc.action+"/"+tc.path, func(t *testing.T) {
			root := t.TempDir()
			file := filepath.Join(root, "src", "sub", "file")
			put(t, file, "contents")
			body := strings.NewReader(`{"from":"src","to":"dest"}`)
			rec := scopedRequest(t, root, effectPolicy(tc.action, tc.path), "POST", "rename", body, "application/json")
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status %d, expected forbidden", rec.Code)
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != "contents" {
				t.Fatalf("source changed %q, err %v", got, err)
			}
		})
	}
}

func TestScopedRenameChecksObservedVictim(t *testing.T) {
	for _, tc := range []struct {
		block, name string
		existing    bool
		want        int
	}{
		{"write", "out/b", false, http.StatusNoContent},
		{"write", "out/b", true, http.StatusForbidden},
		{"read", "out/b", true, http.StatusForbidden},
		{"create", "out/b", true, http.StatusForbidden},
		{"rename", "out/other", true, http.StatusNoContent},
	} {
		root := t.TempDir()
		source, dest := filepath.Join(root, "in", "a"), filepath.Join(root, "out", "b")
		put(t, source, "new")
		if tc.existing {
			put(t, dest, "old")
		} else if err := os.Mkdir(filepath.Dir(dest), 0o700); err != nil {
			t.Fatal(err)
		}
		p := effectPolicy(tc.block, tc.name)
		body := strings.NewReader(`{"from":"in/a","to":"out/b","overwrite":true}`)
		rec := scopedRequest(t, root, p, http.MethodPost, "rename", body, "application/json")
		if rec.Code != tc.want || p.AllowsRename("in/a", "out/b", "file", tc.existing) != (tc.want == http.StatusNoContent) {
			t.Fatalf("move with %+v returned %d", tc, rec.Code)
		}
		want := "new"
		if tc.want == http.StatusForbidden {
			want = "old"
			if data, err := os.ReadFile(source); err != nil || string(data) != "new" {
				t.Fatalf("denied move changed source: %q, %v", data, err)
			}
		} else if _, err := os.Stat(source); !os.IsNotExist(err) {
			t.Fatalf("source remained after successful move: %v", err)
		}
		if data, err := os.ReadFile(dest); err != nil || string(data) != want {
			t.Fatalf("destination = %q, %v, want %q", data, err, want)
		}
	}
}

func TestScopedAgentRejectsAmbiguousPolicy(t *testing.T) {
	r := chi.NewRouter()
	r.Route("/v1/targets/{uid}", func(r chi.Router) { Mount(r, t.TempDir()) })
	header, err := effectPolicy("read", "private").Encode()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/v1/targets/one/scoped/files/list", nil)
	req.Header.Add(sa.FilePolicyHeader, header)
	req.Header.Add(sa.FilePolicyHeader, "invalid")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("duplicate file policies accepted, status %d", rec.Code)
	}
}
