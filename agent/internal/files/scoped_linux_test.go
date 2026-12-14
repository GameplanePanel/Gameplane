package files

import (
	"bytes"
	"encoding/json"
	"errors"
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

func TestScopedMutationLimits(t *testing.T) {
	h := &handler{root: t.TempDir(), policy: &sa.FilePolicy{}, ctx: t.Context()}
	if err := h.entryEffects(-1, make([]string, 128), "leaf", "", true); !errors.Is(err, errArchiveLimit) {
		t.Fatalf("unbounded mutation walk: %v", err)
	}
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes, nil }
	f, err := os.CreateTemp(h.root, "staged")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n, err := h.stagePart(f, strings.NewReader("data")); n != 0 || !errors.Is(err, errNoSpace) || h.reserved != 0 {
		t.Fatalf("staged %d bytes with %d reserved, err = %v", n, h.reserved, err)
	}
}

func TestScopedUploadChecksEveryMissingParent(t *testing.T) {
	root := t.TempDir()
	r := chi.NewRouter()
	r.Route("/v1/targets/{uid}", func(r chi.Router) { Mount(r, root) })
	child := sa.Selector{Path: "a/b/c.txt", Mode: "exact"}
	tree := sa.Selector{Path: "a", Mode: "subtree"}
	parent := sa.Selector{Path: "a/b", Mode: "exact"}
	policy := sa.FilePolicy{UID: "one", Allow: map[string][]sa.Selector{
		"files.upload": {child}, "files.create": {child}, "files.list": {tree},
	}}
	upload := func(want int) {
		t.Helper()
		var data bytes.Buffer
		writer := multipart.NewWriter(&data)
		part, err := writer.CreateFormFile("files", "c.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, "contents"); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		header, err := policy.Encode()
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/targets/one/scoped/files/upload?path=a/b", &data)
		req.Header.Set(sa.FilePolicyHeader, header)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("upload returned %d %s, want %d", rec.Code, rec.Body, want)
		}
		if want == http.StatusForbidden {
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("denied upload left entries %v, err %v", entries, err)
			}
		} else if got, err := os.ReadFile(filepath.Join(root, "a", "b", "c.txt")); err != nil || string(got) != "contents" {
			t.Fatalf("uploaded %q, err %v", got, err)
		}
	}
	upload(http.StatusForbidden)
	policy.Allow["files.mkdir"] = []sa.Selector{tree}
	for _, action := range []string{"files.mkdir", "files.list"} {
		policy.Block = map[string][]sa.Selector{action: {parent}}
		upload(http.StatusForbidden)
	}
	policy.Block = nil
	upload(http.StatusNoContent)
	if err := os.Remove(filepath.Join(root, "a", "b", "c.txt")); err != nil {
		t.Fatal(err)
	}
	delete(policy.Allow, "files.mkdir")
	upload(http.StatusNoContent)
}

func TestScopedFileOperations(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"private", "maps/event/round", "maps/event/blocked", "maps/sibling", "maps/event/[1.20.1] Sodium.jar"} {
		dst := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(f), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := chi.NewRouter()
	r.Route("/v1/targets/{uid}", func(r chi.Router) { Mount(r, root) })
	subtree := sa.Selector{Path: "maps/event", Mode: "subtree"}
	blocked := sa.Selector{Path: "maps/event/blocked", Mode: "exact"}
	policy := sa.FilePolicy{UID: "one", Allow: map[string][]sa.Selector{}, Block: map[string][]sa.Selector{"files.read": {blocked}}}
	for _, key := range strings.Fields("list read download create write mkdir rename delete upload archiveDownload archiveCreate") {
		policy.Allow["files."+key] = []sa.Selector{subtree}
	}
	policy.Allow["files.stat"] = []sa.Selector{{Path: "private", Mode: "exact"}}
	call := func(uid, method, url string, body io.Reader, contentType string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, "/v1/targets/"+uid+"/scoped/files/"+url, body)
		header, err := policy.Encode()
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(sa.FilePolicyHeader, header)
		req.Header.Set("Content-Type", contentType)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	// The same exact Block can be absent from or present in the selected tree.
	// The worker makes the decision without exposing any descendant names.
	readReview := func(tag string) (map[string]bool, string) {
		t.Helper()
		rec := call("one", http.MethodGet, "review?path=maps/event&policyTag="+tag, nil, "")
		var got struct {
			Actions map[string]bool `json:"actions"`
			Tag     string          `json:"policyTag"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Tag == "" || strings.Contains(rec.Body.String(), "blocked") {
			t.Fatalf("selection review: %d %s", rec.Code, rec.Body)
		}
		return got.Actions, got.Tag
	}
	original := filepath.Join(root, "maps", "event", "blocked")
	other := filepath.Join(root, "maps", "event", "allowed")
	if err := os.Rename(original, other); err != nil {
		t.Fatal(err)
	}
	actions, tag := readReview("")
	for _, verb := range []string{"archiveCreate", "archiveDownload", "delete"} {
		if !actions[verb] {
			t.Fatalf("absent blocked child suppressed %s", verb)
		}
	}
	if rec := call("one", http.MethodGet, "archive?path=maps/event", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("allowed archive: %d %s", rec.Code, rec.Body)
	}
	if reused, _ := readReview(tag); reused != nil {
		t.Fatal("unchanged policy repeated the walk")
	}
	if err := os.Rename(other, original); err != nil {
		t.Fatal(err)
	}
	actions, _ = readReview("")
	for _, verb := range []string{"archiveCreate", "archiveDownload", "delete"} {
		if actions[verb] {
			t.Fatalf("present blocked child permitted %s", verb)
		}
	}
	if rec := call("one", http.MethodDelete, "delete?path=maps/event&recursive=true", nil, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("mixed directory delete: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatal(err)
	}
	if rec := call("two", http.MethodGet, "review?path=maps/event", nil, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("replaced target accepted directory review: %d", rec.Code)
	}
	for _, c := range []struct {
		method, url string
		want        int
	}{
		{"GET", "stat?path=private", 200}, {"GET", "read?path=private", 403}, {"GET", "stat?path=absent", 403},
		{"GET", "download?path=maps/event/round", 200}, {"GET", "download?path=maps/event/blocked", 403}, {"GET", "stat?path=maps/event/round", 403},
		{"GET", "list?path=maps/sibling", 403}, {"GET", "read?path=maps/event/%252e%252e/private", 403},
		{"GET", "read?path=maps/event/%5B1.20.1%5D+Sodium.jar", 200},
		{"GET", "archive?path=maps/event", 403}, {"DELETE", "delete?path=maps/event&recursive=true", 403},
	} {
		if got := call("one", c.method, c.url, nil, "").Code; got != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.url, got, c.want)
		}
	}
	for _, c := range []struct{ p, name string }{{"/", "maps"}, {"maps", "event"}} {
		rec := call("one", "GET", "list?path="+c.p, nil, "")
		var rows []Entry
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || rec.Code != 200 || len(rows) != 1 || rows[0].Name != c.name || !rows[0].Dir {
			t.Fatalf("list %s: %d %s", c.p, rec.Code, rec.Body.String())
		}
		if c.p == "/" && (rows[0].Size != 0 || rows[0].ModTime != "") {
			t.Fatalf("breadcrumb leaked metadata: %+v", rows[0])
		}
	}
	if rec := call("two", "GET", "stat?path=private", nil, ""); rec.Code != 403 {
		t.Error("stale uid allowed")
	}
	if rec := call("one", "POST", "rename", strings.NewReader(`{"from":"maps/event/round","to":"private"}`), "application/json"); rec.Code != 403 {
		t.Fatal(rec.Code)
	}
	var data bytes.Buffer
	writer := multipart.NewWriter(&data)
	for _, name := range []string{"first", "blocked"} {
		part, err := writer.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(part, "upload"); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if rec := call("one", "POST", "upload?path=maps/event", &data, writer.FormDataContentType()); rec.Code != 403 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "maps", "event", "first")); !os.IsNotExist(err) {
		t.Fatal("first multipart file was committed")
	}
	if b, err := os.ReadFile(filepath.Join(root, "maps", "event", "round")); err != nil || string(b) != "maps/event/round" {
		t.Fatal("mixed operation changed source")
	}
	if rec := call("one", "POST", "rename", strings.NewReader(`{"from":"maps/event/round","to":"maps/event/renamed"}`), "application/json"); rec.Code != http.StatusNoContent {
		t.Fatal(rec.Code, rec.Body.String())
	}
	// An overwrite-only role cannot safely rename if a game process removes
	// the victim while the agent checks the source. Both original files survive.
	round := sa.Selector{Path: "maps/event/renamed", Mode: "exact"}
	victim := sa.Selector{Path: "maps/sibling", Mode: "exact"}
	policy.Allow = map[string][]sa.Selector{
		"files.rename": {round, victim}, "files.delete": {round},
		"files.read": {round, victim}, "files.write": {victim},
	}
	move := `{"from":"maps/event/renamed","to":"maps/sibling","overwrite":true}`
	if rec := call("one", "POST", "rename", strings.NewReader(move), "application/json"); rec.Code != http.StatusForbidden {
		t.Fatalf("overwrite-only rename %d: %s", rec.Code, rec.Body.String())
	}
	for name, want := range map[string]string{"maps/event/renamed": "maps/event/round", "maps/sibling": "maps/sibling"} {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil || string(raw) != want {
			t.Fatalf("refused rename changed %s: %q %v", name, raw, err)
		}
	}
	policy.Allow["files.create"], policy.Allow["files.list"] = []sa.Selector{victim}, []sa.Selector{victim}
	if rec := call("one", "POST", "rename", strings.NewReader(move), "application/json"); rec.Code != http.StatusNoContent {
		t.Fatalf("authorized cross-folder overwrite %d: %s", rec.Code, rec.Body.String())
	}
}
