package files

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Reading a session or asking its size answers 404 once the session is unknown
// or closed, and 500 when its copy cannot be read.
func TestEditViewAnswersFailures(t *testing.T) {
	root := resolvedTempDir(t)
	h := &handler{root: root}
	add := func(id string, done bool) {
		t.Helper()
		tmp, err := os.Create(filepath.Join(root, "copy-"+id))
		if err != nil {
			t.Fatal(err)
		}
		if err := tmp.Close(); err != nil {
			t.Fatal(err)
		}
		timer := time.NewTimer(time.Hour)
		t.Cleanup(func() { timer.Stop() })
		h.edits.byID[id] = &editSession{id: id, path: "world.dat", tmp: tmp, done: done, timer: timer}
	}
	h.edits.byID = map[string]*editSession{}
	add("closed", true)
	add("unreadable", false)

	for _, view := range []struct {
		name, query string
		handle      http.HandlerFunc
	}{
		{"read", "&offset=0&length=8", h.editRead},
		{"stat", "", h.editStat},
	} {
		for id, want := range map[string]int{
			"unknown":    http.StatusNotFound,
			"closed":     http.StatusNotFound,
			"unreadable": http.StatusInternalServerError,
		} {
			t.Run(view.name+" "+id, func(t *testing.T) {
				rr := httptest.NewRecorder()
				view.handle(rr, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/files/edit?path=/world.dat&id="+id+view.query, nil))
				if rr.Code != want {
					t.Fatalf("status = %d, want %d; body=%s", rr.Code, want, rr.Body)
				}
			})
		}
	}
}
