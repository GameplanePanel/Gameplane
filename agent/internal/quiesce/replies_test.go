package quiesce

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/rcon"
)

func survivalQuiesceSpec() *caps.Quiesce {
	return &caps.Quiesce{
		Quiesce:   []string{"autosave off", "save now"},
		Unquiesce: []string{"autosave on"},
		Replies: []caps.QuiesceReply{
			{Command: "autosave off", Pattern: `Autosave (is )?off`},
			{Command: "save now", Pattern: `World saved in \d+ ms`},
			{Command: "autosave on", Pattern: `Autosave (is )?on`},
		},
	}
}

func post(t *testing.T, r http.Handler, path string) (int, response) {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil))
	return w.Code, decodeResponse(t, w.Body.Bytes())
}

func TestVerifiedPausesAnyGameWithDeclaredReplies(t *testing.T) {
	replies := map[string]string{"autosave off": "Autosave off\n", "save now": "World saved in 12 ms", "autosave on": "Autosave is on"}
	rc := &fakeRcon{respond: func(cmd string) (string, error) { return replies[cmd], nil }}
	r := chi.NewRouter()
	MountVerified(r, rcon.NewCommands(rc), "survival-game", survivalQuiesceSpec())
	if code, got := post(t, r, "/quiesce"); code != http.StatusOK || got.Outcome != "paused" || !got.Quiesced {
		t.Fatalf("pause: %d %+v", code, got)
	}
	if code, got := post(t, r, "/unquiesce"); code != http.StatusOK || got.Outcome != "resumed" || got.Quiesced {
		t.Fatalf("resume: %d %+v", code, got)
	}
	if want := []string{"autosave off", "save now", "autosave on"}; !reflect.DeepEqual(rc.calls(), want) {
		t.Fatalf("commands = %v, want %v", rc.calls(), want)
	}
}

func TestVerifiedRejectsOtherRepliesAndResumes(t *testing.T) {
	for _, reply := range []string{"", "Unknown command", "Error: World saved in 12 ms", "World saved in 12 ms, but the disk is full"} {
		t.Run(reply, func(t *testing.T) {
			rc := &fakeRcon{respond: func(cmd string) (string, error) {
				switch cmd {
				case "autosave off":
					return "Autosave off", nil
				case "save now":
					return reply, nil
				}
				return "Autosave on", nil
			}}
			r := chi.NewRouter()
			MountVerified(r, rcon.NewCommands(rc), "survival-game", survivalQuiesceSpec())
			if code, got := post(t, r, "/quiesce"); code != http.StatusBadGateway || got.Outcome != "" {
				t.Fatalf("reply %q: %d %+v", reply, code, got)
			}
			if want := []string{"autosave off", "save now", "autosave on"}; !reflect.DeepEqual(rc.calls(), want) {
				t.Fatalf("commands = %v, want %v", rc.calls(), want)
			}
		})
	}
}

// The first pause command can reach the game before its reply is lost.
func TestVerifiedResumesAfterLostFirstReply(t *testing.T) {
	rc := &fakeRcon{
		respond:  func(string) (string, error) { return "Autosave on", nil },
		failNext: map[string]error{"autosave off": errors.New("timeout")},
	}
	r := chi.NewRouter()
	MountVerified(r, rcon.NewCommands(rc), "survival-game", survivalQuiesceSpec())
	if code, _ := post(t, r, "/quiesce"); code != http.StatusBadGateway {
		t.Fatalf("lost reply: %d", code)
	}
	if want := []string{"autosave off", "autosave on"}; !reflect.DeepEqual(rc.calls(), want) {
		t.Fatalf("commands = %v, want %v", rc.calls(), want)
	}
}

func TestVerifiedIgnoresDeclarationsItCannotCheck(t *testing.T) {
	for name, change := range map[string]func(*caps.Quiesce){
		"no replies":      func(q *caps.Quiesce) { q.Replies = nil },
		"missing reply":   func(q *caps.Quiesce) { q.Replies = q.Replies[:2] },
		"invalid pattern": func(q *caps.Quiesce) { q.Replies[0].Pattern = "(" },
		"escaped anchor":  func(q *caps.Quiesce) { q.Replies[0].Pattern = "off)|(?:" },
		"empty pattern":   func(q *caps.Quiesce) { q.Replies[0].Pattern = "" },
		"matches nothing": func(q *caps.Quiesce) { q.Replies[0].Pattern = ".*" },
		"no resume":       func(q *caps.Quiesce) { q.Unquiesce = nil },
	} {
		t.Run(name, func(t *testing.T) {
			spec := survivalQuiesceSpec()
			change(spec)
			rc := &fakeRcon{}
			r := chi.NewRouter()
			MountVerified(r, rcon.NewCommands(rc), "survival-game", spec)
			for _, path := range []string{"/quiesce", "/unquiesce"} {
				if code, got := post(t, r, path); code != http.StatusOK || got.Outcome != "unsupported" || got.Quiesced {
					t.Fatalf("%s: %d %+v", path, code, got)
				}
			}
			if len(rc.calls()) != 0 {
				t.Fatalf("commands sent: %v", rc.calls())
			}
		})
	}
}

// A Minecraft Java module that declares its replies replaces the built-in ones.
func TestVerifiedDeclaredRepliesWinForMinecraft(t *testing.T) {
	spec := minecraftQuiesceSpec()
	spec.Replies = []caps.QuiesceReply{
		{Command: "save-off", Pattern: "Sauvegarde coupée"},
		{Command: "save-all flush", Pattern: "Partie sauvegardée"},
		{Command: "save-on", Pattern: "Sauvegarde active"},
	}
	replies := map[string]string{"save-off": "Sauvegarde coupée", "save-all flush": "Partie sauvegardée"}
	rc := &fakeRcon{respond: func(cmd string) (string, error) { return replies[cmd], nil }}
	r := chi.NewRouter()
	MountVerified(r, rcon.NewCommands(rc), "minecraft-java", spec)
	if code, got := post(t, r, "/quiesce"); code != http.StatusOK || got.Outcome != "paused" {
		t.Fatalf("pause: %d %+v", code, got)
	}
}
