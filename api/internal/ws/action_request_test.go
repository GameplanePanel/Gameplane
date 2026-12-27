package ws

import (
	"net/http"
	"testing"
)

func TestScopedActionRejectsAmbiguousInputBeforeAttach(t *testing.T) {
	stdin := &fakeStdinWriter{}
	f := unturnedShortcut(t, stdin)
	for _, payload := range []string{
		`{"id":"list-players","ID":"save-world"}`,
		`{"id":"save-world","params":null}`,
		`{"id":"kick-player","params":{"player":"Alex","player":"Sam"}}`,
		`{"id":"kick-player","params":{"player":"Alex","reason":null}}`,
		`{"id":"kick-player","params":{"player":"Alex","reason":42}}`,
	} {
		f.post(payload, http.StatusBadRequest, "")
		if stdin.called {
			t.Fatalf("attached to the game on invalid input %s", payload)
		}
	}
	f.post(`{"id":"kick-player","params":{"player":"Alex"},"definition":"client","consoleShortcut":false}`, http.StatusOK, "")
	if !stdin.called || !stdin.capture || len(stdin.lines) != 1 || stdin.lines[0] != "Kick Alex/No reason given" {
		t.Fatalf("valid input lost the default or the server-selected console path: %+v", stdin)
	}
}
