package files

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/target"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestScopedReadinessChecksUIDAndEmptyPolicy(t *testing.T) {
	root := t.TempDir()
	r := chi.NewRouter()
	Mount(r, root)
	r.Route("/v1/targets/{uid}", func(r chi.Router) {
		r.Use(target.Guard("one"))
		Mount(r, root)
	})
	header := func(uid string, grant bool) string {
		p := sa.FilePolicy{UID: uid, Allow: map[string][]sa.Selector{}}
		if grant {
			p.Allow["files.stat"] = []sa.Selector{{Path: ".", Mode: "subtree"}}
		}
		encoded, err := p.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	const route = "/v1/targets/one/scoped/files/ready"
	valid := header("one", false)
	for _, tc := range []struct {
		path, policy, body string
		duplicate          bool
		status             int
	}{
		{route, valid, "", false, 200},
		{route, "", "", false, 403},
		{route, valid, "", true, 403},
		{route, header("two", false), "", false, 403},
		{route, header("one", true), "", false, 403},
		{route + "?path=/", valid, "", false, 403},
		{route, valid, "ignored", false, 403},
		{"/v1/targets/two/scoped/files/ready", header("two", false), "", false, 404},
		{"/v1/targets/one/files/ready", valid, "", false, 404},
		{"/scoped/files/ready", valid, "", false, 403},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, strings.NewReader(tc.body))
		if tc.policy != "" {
			req.Header.Set(sa.FilePolicyHeader, tc.policy)
		}
		if tc.duplicate {
			req.Header.Add(sa.FilePolicyHeader, tc.policy)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != tc.status || (strings.TrimSpace(rec.Body.String()) == `{"uid":"one"}`) != (tc.status == http.StatusOK) {
			t.Fatalf("%s: status %d body %q, want %d", tc.path, rec.Code, rec.Body, tc.status)
		}
	}
}
