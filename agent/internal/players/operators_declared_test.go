package players

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
)

func readDeclaredOperators(t *testing.T, game, file, body string, list *caps.OperatorList) *httptest.ResponseRecorder {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	Mount(r, &fakeRcon{}, game, &caps.PlayerActions{Operators: list}, root)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/players/operators", nil))
	return w
}

func TestOperatorsReadDeclaredFile(t *testing.T) {
	t.Parallel()
	list := &caps.OperatorList{File: "config/admins.json", NameKey: "nick", IDKey: "steamId"}
	w := readDeclaredOperators(t, "survival-game", "config/admins.json",
		`[{"nick":"Zoe","steamId":"2","password":"hidden"},{"steamId":"1","name":"ignored"}]`, list)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
	if got, want := strings.TrimSpace(w.Body.String()), `[{"name":"","uuid":"1"},{"name":"Zoe","uuid":"2"}]`; got != want {
		t.Fatalf("operators = %s, want %s", got, want)
	}
}

func TestOperatorsDeclaredKeysDefaultToNameAndUUID(t *testing.T) {
	t.Parallel()
	w := readDeclaredOperators(t, "survival-game", "admins.json", `[{"name":"Alex","uuid":"a"}]`, &caps.OperatorList{File: "admins.json"})
	if got, want := strings.TrimSpace(w.Body.String()), `[{"name":"Alex","uuid":"a"}]`; w.Code != http.StatusOK || got != want {
		t.Fatalf("status=%d operators = %s, want %s", w.Code, got, want)
	}
}

func TestOperatorsRejectDeclaredWrongType(t *testing.T) {
	t.Parallel()
	w := readDeclaredOperators(t, "survival-game", "admins.json", `[{"name":"Alex","uuid":{"secret":"x"}}]`, &caps.OperatorList{File: "admins.json"})
	if w.Code != http.StatusBadGateway || w.Body.String() != "operator list unavailable\n" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
}

func TestOperatorsDeclaredFileStaysInDataRoot(t *testing.T) {
	t.Parallel()
	w := readDeclaredOperators(t, "survival-game", "admins.json", `[]`, &caps.OperatorList{File: "../admins.json"})
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
}
