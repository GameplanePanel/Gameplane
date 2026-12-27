package mods

import (
	"archive/zip"
	"bytes"
	"context"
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

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/target"
)

const scopedModPath = "/v1/targets/live/scoped/content/v1/mods/"

func scopedModServer(t *testing.T, h *handler) *httptest.Server {
	t.Helper()
	router := chi.NewRouter()
	router.Route("/v1/targets/{uid}", func(r chi.Router) {
		r.Use(target.Guard("live"))
		h.mount(r)
	})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

func TestRejectedScopedInstallsDoNotCreateDirectories(t *testing.T) {
	data := t.TempDir()
	h := newHandler(data, modsSpec("nested/mods", &caps.ModInstall{AllowedHosts: []string{"example.com"}}))
	h.client = mockHTTPClient("unexpected download")
	srv := scopedModServer(t, h)
	const url = "https://example.com/alpha.jar"
	meta := &ModMeta{Provider: "source", ProjectID: "p"}
	for _, tc := range []struct {
		request installReq
		want    int
	}{
		{installReq{URL: url}, http.StatusBadRequest},
		{installReq{Intent: "url", URL: url, Meta: meta}, http.StatusBadRequest},
		{installReq{Intent: "install", URL: url}, http.StatusBadRequest},
		{installReq{Intent: "update", URL: url, Replaces: "old.jar", Meta: meta}, http.StatusConflict},
	} {
		if got, body := do(t, srv, http.MethodPost, scopedModPath+"install", tc.request); got != tc.want {
			t.Fatalf("%q returned %d, want %d: %s", tc.request.Intent, got, tc.want, body)
		}
		if entries, err := os.ReadDir(data); err != nil || len(entries) != 0 {
			t.Fatalf("%q changed the data root: entries=%v err=%v", tc.request.Intent, entries, err)
		}
	}
}

func TestScopedContentRefusesDirectoryAndManifestAliases(t *testing.T) {
	data, outside := t.TempDir(), t.TempDir()
	h := newHandler(data, modsSpec("nested/mods", &caps.ModInstall{AllowedHosts: []string{"example.com"}}))
	h.client = mockHTTPClient("original")
	srv := scopedModServer(t, h)
	if err := os.Symlink(outside, filepath.Join(data, "nested")); err != nil {
		t.Fatal(err)
	}
	if status, _ := postUploadAt(t, srv, scopedModPath+"upload", "file", "alpha.jar", []byte("p")); status < 400 {
		t.Fatalf("upload through alias: %d", status)
	}
	in := installReq{Intent: "url", URL: "https://example.com/alpha.jar"}
	if status, _ := do(t, srv, "POST", scopedModPath+"install", in); status < 400 {
		t.Fatalf("install through alias: %d", status)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("created entries through alias: %v %v", entries, err)
	}
	foreign := filepath.Join(outside, "mods")
	if err := os.Mkdir(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	secWriteFile(t, filepath.Join(foreign, "alpha.jar"), []byte("x"))
	if status, body := do(t, srv, "GET", "/v1/targets/live/scoped/content/v1/mods", nil); status < 400 || bytes.Contains(body, []byte("alpha.jar")) {
		t.Fatalf("listed through alias: %d %s", status, body)
	}
	if status, _ := do(t, srv, http.MethodDelete, strings.TrimSuffix(scopedModPath, "/")+"?name=alpha.jar", nil); status != http.StatusBadRequest {
		t.Fatalf("removal through alias: %d", status)
	}
	assertRemovalFile(t, filepath.Join(foreign, "alpha.jar"), "x")
	if err := os.Remove(filepath.Join(data, "nested")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	secWriteFile(t, filepath.Join(h.dir, "alpha.jar"), []byte("original"))
	secret := secWriteFile(t, filepath.Join(foreign, manifestName), []byte(`{"version":1,"mods":{"alpha.jar":{"provider":"r","projectId":"foreign"}}}`))
	if err := os.Symlink(secret, filepath.Join(h.dir, manifestName)); err != nil {
		t.Fatal(err)
	}
	if status, body := do(t, srv, "GET", "/v1/targets/live/scoped/content/v1/mods", nil); status != 200 || bytes.Contains(body, []byte("foreign")) {
		t.Fatalf("aliased manifest: %d %s", status, body)
	}
	in.Intent, in.Replaces, in.Meta = "update", "alpha.jar", &ModMeta{Provider: "r", ProjectID: "foreign"}
	if status, _ := do(t, srv, "POST", scopedModPath+"install", in); status != http.StatusConflict {
		t.Fatalf("update through manifest alias: %d", status)
	}
}

type modTransportFunc func(*http.Request) (*http.Response, error)

func (f modTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestScopedInstallRechecksInstalledFileAndProject(t *testing.T) {
	for _, mode := range []string{"missing", "alias", "replaced", "reassigned", "same file", "new name"} {
		t.Run(mode, func(t *testing.T) {
			h := newHandler(t.TempDir(), modsSpec("mods", &caps.ModInstall{AllowedHosts: []string{"example.com"}}))
			if err := os.Mkdir(h.dir, 0o755); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(h.dir, "alpha.jar")
			other := secWriteFile(t, filepath.Join(h.dir, "other.jar"), []byte("untouched"))
			switch mode {
			case "missing":
			case "alias":
				if err := os.Symlink("other.jar", old); err != nil {
					t.Fatal(err)
				}
			default:
				secWriteFile(t, old, []byte("old"))
			}
			ledger := secWriteFile(t, filepath.Join(h.dir, manifestName), []byte(`{"version":1,"mods":{"alpha.jar":{"provider":"r","projectId":"p"}}}`))
			h.client = &http.Client{Transport: modTransportFunc(func(req *http.Request) (*http.Response, error) {
				switch mode {
				case "replaced":
					if err := os.Rename(old, old+".previous"); err != nil {
						return nil, err
					}
					if err := os.WriteFile(old, []byte("preserve"), 0o600); err != nil {
						return nil, err
					}
				case "reassigned":
					if err := os.WriteFile(ledger, []byte(`{"version":1,"mods":{"alpha.jar":{"provider":"r","projectId":"other"}}}`), 0o600); err != nil {
						return nil, err
					}
				}
				return &http.Response{Request: req, Body: io.NopCloser(strings.NewReader("new")), StatusCode: 200}, nil
			})}
			in := installReq{Intent: "update", Replaces: "alpha.jar", Name: "alpha.jar", URL: "https://example.com/alpha.jar", Meta: &ModMeta{Provider: "r", ProjectID: "p", VersionID: "v2"}}
			if mode == "new name" || mode == "missing" {
				in.Name = "beta.jar"
			}
			status, body := do(t, scopedModServer(t, h), "POST", scopedModPath+"install", in)
			assertRemovalFile(t, other, "untouched")
			switch mode {
			case "new name", "same file":
				if status != 200 {
					t.Fatalf("upgrade: %d %s", status, body)
				}
				assertRemovalFile(t, filepath.Join(h.dir, in.Name), "new")
				if mode == "new name" {
					if _, err := os.Lstat(old); !errors.Is(err, os.ErrNotExist) {
						t.Fatal("old file remains")
					}
				}
			default:
				if status != 409 {
					t.Fatalf("stale source: %d %s", status, body)
				}
				if mode == "replaced" {
					assertRemovalFile(t, old, "preserve")
				}
				if mode == "reassigned" {
					assertRemovalFile(t, old, "old")
				}
				if _, err := os.Lstat(filepath.Join(h.dir, "beta.jar")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("update became an install")
				}
			}
		})
	}
}

func TestScopedArchivePublicationIsExclusiveAndRejectsAmbiguousMembers(t *testing.T) {
	h := newHandler(t.TempDir(), &caps.Mods{Path: "plugins", Extract: true, Extensions: []string{".zip"}})
	srv := scopedModServer(t, h)
	upload := func(filename string, entries []secEntry) int {
		t.Helper()
		status, _ := postUploadAt(t, srv, scopedModPath+"upload", "file", filename, secZip(t, entries))
		return status
	}
	if status := upload("cool.zip", []secEntry{{"plugins/A.dll", "keep"}}); status != 200 {
		t.Fatal(status)
	}
	if status := upload("cool.zip", []secEntry{{"plugins/A.dll", "replace"}}); status != 409 {
		t.Fatal(status)
	}
	assertRemovalFile(t, filepath.Join(h.dir, "cool", "plugins", "A.dll"), "keep")
	if status := upload("hidden .zip", []secEntry{{"A.dll", "hidden"}}); status != http.StatusBadRequest {
		t.Fatalf("unlistable archive folder: %d", status)
	}
	for _, entry := range []string{"a/../B.dll", `..\B.dll`, "B.dll", "./B.dll"} {
		if status := upload("bad.zip", []secEntry{{"B.dll", "original"}, {entry, "shadow"}}); status < 400 {
			t.Fatalf("%q: %d", entry, status)
		}
		if _, err := os.Stat(filepath.Join(h.dir, "bad")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("published invalid package")
		}
	}
	secNoStaging(t, h.dir)
}

func TestScopedManifestAndFilesStayInOriginalDirectory(t *testing.T) {
	data, outside := t.TempDir(), t.TempDir()
	h := newHandler(data, modsSpec("mods", &caps.ModInstall{AllowedHosts: []string{"example.com"}}))
	if err := os.Mkdir(h.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	before := filepath.Join(data, "before")
	h.client = &http.Client{Transport: modTransportFunc(func(req *http.Request) (*http.Response, error) {
		if err := os.Rename(h.dir, before); err != nil {
			return nil, err
		}
		if err := os.Symlink(outside, h.dir); err != nil {
			return nil, err
		}
		return &http.Response{Request: req, Body: io.NopCloser(strings.NewReader("content")), StatusCode: 200}, nil
	})}
	req := installReq{Intent: "install", URL: "https://example.com/approved.jar?token=hidden#private", Meta: &ModMeta{Provider: "source", ProjectID: "approved"}}
	status, body := do(t, scopedModServer(t, h), "POST", scopedModPath+"install", req)
	if status != http.StatusOK {
		t.Fatalf("anchored install: %d %s", status, body)
	}
	assertRemovalFile(t, filepath.Join(before, "approved.jar"), "content")
	if m := readManifest(t, before)["approved.jar"]; m == nil || m.ProjectID != "approved" || m.SourceURL != "https://example.com/approved.jar" {
		t.Fatalf("missing metadata: %#v", m)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) > 0 {
		t.Fatalf("redirected operation: %v %v", entries, err)
	}
}

func TestContentRemovalRequiresListedKind(t *testing.T) {
	for _, extract := range []bool{false, true} {
		h := newHandler(t.TempDir(), &caps.Mods{Path: "mods", Extensions: []string{".jar"}, Extract: extract})
		if err := os.Mkdir(h.dir, 0o755); err != nil {
			t.Fatal(err)
		}
		protected := secWriteFile(t, filepath.Join(h.dir, "private.cfg"), []byte("kept"))
		srv := scopedModServer(t, h)
		for _, query := range []string{"name=private.cfg", "name=private.cfg&name=visible.jar"} {
			if status, _ := do(t, srv, "DELETE", "/v1/targets/live/scoped/content/v1/mods?"+query, nil); status < 400 {
				t.Fatalf("delete %q: %d", query, status)
			}
		}
		assertRemovalFile(t, protected, "kept")
	}
}

func TestScopedPublicationRejectsReplacedTemporaryFile(t *testing.T) {
	root := secRoot(t)
	tmp, err := newModTemp(root, ".up-")
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.discard()
	if err := root.Rename(tmp.name, "displaced"); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(tmp.name, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := modPublication{root: root, name: "target.jar", exclusive: true}
	if err := p.installTemp(t.Context(), tmp, false, 100); !errors.Is(err, errContentChanged) {
		t.Fatalf("changed temporary file: %v", err)
	}
	tmp.discard()
	if data, err := root.ReadFile(tmp.name); err != nil || string(data) != "other" {
		t.Fatal("unrelated file removed")
	}
	if _, err := root.Stat("target.jar"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unverified content published")
	}
}

func TestScopedContentCancellationAndAmbiguousUpload(t *testing.T) {
	h := newHandler(t.TempDir(), modsSpec("mods", &caps.ModInstall{AllowedHosts: []string{"example.com"}}))
	router := chi.NewRouter()
	router.Route("/v1/targets/{uid}", func(r chi.Router) {
		r.Use(target.Guard("live"))
		h.mount(r)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.client = &http.Client{Transport: modTransportFunc(func(req *http.Request) (*http.Response, error) {
		cancel()
		return &http.Response{Request: req, Body: io.NopCloser(strings.NewReader("content")), StatusCode: 200}, nil
	})}
	body, err := json.Marshal(installReq{Intent: "url", URL: "https://example.com/cancelled.jar"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "POST", scopedModPath+"install", bytes.NewReader(body)))
	if rec.Code < 400 || ctx.Err() == nil {
		t.Fatal("cancelled install succeeded")
	}
	for _, names := range [][]string{{"one.jar", "two.jar"}, {"../one.jar"}} {
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		for _, name := range names {
			part, err := form.CreateFormFile("file", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte("content")); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), "POST", scopedModPath+"upload", &buf)
		req.Header.Set("Content-Type", form.FormDataContentType())
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != 400 {
			t.Fatalf("ambiguous upload %v: %d", names, resp.Code)
		}
	}
	if entries, err := os.ReadDir(h.dir); err != nil || len(entries) > 0 {
		t.Fatalf("unexpected upload %v %v", entries, err)
	}
}

func TestScopedContentRejectsSymlinkArchiveAndExistingSymlink(t *testing.T) {
	h := newHandler(t.TempDir(), &caps.Mods{Path: "mods", Extract: true, Extensions: []string{".zip"}})
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	head := &zip.FileHeader{Name: "alias"}
	head.SetMode(os.ModeSymlink | 0o777)
	part, err := zw.CreateHeader(head)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(part, "other"); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	if status, _ := postUploadAt(t, scopedModServer(t, h), scopedModPath+"upload", "file", "bad.zip", data.Bytes()); status != 400 {
		t.Fatalf("symlink in archive: %d", status)
	}
	secNoStaging(t, h.dir)
	h = newHandler(t.TempDir(), modsSpec("mods", &caps.ModInstall{AllowedHosts: []string{"example.com"}}))
	h.client = mockHTTPClient("new")
	if err := os.Mkdir(h.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := secWriteFile(t, filepath.Join(h.dir, "other.jar"), []byte("keep"))
	link := filepath.Join(h.dir, "same.jar")
	if err := os.Symlink("other.jar", link); err != nil {
		t.Fatal(err)
	}
	req := installReq{Intent: "url", URL: "https://example.com/same.jar"}
	if status, _ := do(t, scopedModServer(t, h), "POST", scopedModPath+"install", req); status != 409 {
		t.Fatalf("install over symlink: %d", status)
	}
	assertRemovalFile(t, other, "keep")
	if dest, err := os.Readlink(link); err != nil || dest != "other.jar" {
		t.Fatal("replaced existing alias")
	}
}
