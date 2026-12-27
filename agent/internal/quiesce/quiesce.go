// Package quiesce exposes /quiesce and /unquiesce endpoints used by the
// Backup controller to flush in-flight game state to disk before a
// snapshot is taken (and resume it after).
//
// The command sequences are per-game and declared by the module's
// template (spec.capabilities.quiesce), e.g. Minecraft toggles
// auto-save with "save-off" + "save-all flush" / "save-on" over RCON.
// A verified pause reports unsupported before issuing any RCON command when
// the agent cannot check the declared sequence. The operator decides whether
// that permits a backup to proceed based on any earlier pause attempt.
package quiesce

import (
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	"github.com/GameplanePanel/gameplane/agent/internal/rcon"
)

// Rcon is the slice of *rcon.Client we actually use. Defined here as
// an interface so tests can swap in a recording fake.
type Rcon = rcon.Executor

// Quiescer encapsulates the game-specific RCON sequence for pausing
// writes (Quiesce) and resuming them (Unquiesce). Implementations
// return Supported()=false when the game cannot quiesce; the HTTP
// handler turns that into a 200 with quiesced=false rather than a
// hard error.
type Quiescer interface {
	Supported() bool
	Quiesce(rc Rcon) error
	Unquiesce(rc Rcon) error
}

// Pick builds the legacy quiescer from spec.capabilities.quiesce. It reports
// unsupported unless the template supplies both a pause and a resume sequence.
func Pick(spec *caps.Quiesce) Quiescer {
	if spec != nil && len(spec.Quiesce) > 0 && len(spec.Unquiesce) > 0 {
		return newDeclaredQuiescer(spec)
	}
	return unsupportedQuiescer{}
}

type response struct {
	Quiesced bool   `json:"quiesced"`
	Outcome  string `json:"outcome,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Mount preserves the legacy declaration-driven endpoints for older clients.
func Mount(r chi.Router, rc *rcon.Commands, game string, spec *caps.Quiesce) {
	mount(r, rc, game, Pick(spec), false)
}

// MountVerified serves the declared sequence when the module names the reply
// that confirms each of its commands. An unsupported response means this
// request sent no command. A previous request may still have paused the game
// before losing its reply.
func MountVerified(r chi.Router, rc *rcon.Commands, game string, spec *caps.Quiesce) {
	mount(r, rc, game, verifiedQuiescer(game, spec), true)
}

func verifiedQuiescer(game string, spec *caps.Quiesce) Quiescer {
	if spec == nil || len(spec.Quiesce) == 0 || len(spec.Unquiesce) == 0 {
		return unsupportedQuiescer{}
	}
	replies := spec.Replies
	// Minecraft Java modules older than spec.capabilities.quiesce.replies.
	if len(replies) == 0 && game == "minecraft-java" &&
		slices.Equal(spec.Quiesce, []string{"save-off", "save-all flush"}) &&
		slices.Equal(spec.Unquiesce, []string{"save-on"}) {
		replies = minecraftSaveReplies
	}
	accepted, err := compileReplies(replies)
	if err == nil {
		err = accepted.cover(spec.Quiesce, spec.Unquiesce)
	}
	if err != nil {
		slog.Warn("backups do not pause this game: its quiesce commands cannot be checked", "game", game, "err", err)
		return unsupportedQuiescer{}
	}
	declared := newDeclaredQuiescer(spec)
	declared.rollbackFirst = true
	return verifiedSequence{declared, accepted}
}

func mount(r chi.Router, rc *rcon.Commands, game string, q Quiescer, verified bool) {
	handle := func(path, outcome string, paused bool, run func(Rcon) error) {
		r.Post(path, func(w http.ResponseWriter, req *http.Request) {
			if !q.Supported() {
				httpjson.Write(w, http.StatusOK, response{Outcome: "unsupported", Reason: "game does not support quiesce"})
				return
			}
			err := rc.Sequence(req.Context(), run)
			if err != nil {
				slog.Warn("backup command failed", "path", path, "game", game, "err", err)
				httpjson.Write(w, http.StatusBadGateway, response{Quiesced: !paused, Reason: "backup command failed"})
				return
			}
			ack := response{Quiesced: paused}
			if verified {
				ack.Outcome = outcome
			}
			httpjson.Write(w, http.StatusOK, ack)
		})
	}
	handle("/quiesce", "paused", true, q.Quiesce)
	handle("/unquiesce", "resumed", false, q.Unquiesce)
}

// MountMinecraftFlush cannot pause or resume saving. Even a lost response
// leaves the game free to write; the caller can repeat the same checkpoint.
func MountMinecraftFlush(r chi.Router, rc *rcon.Commands) {
	r.Post("/flush", func(w http.ResponseWriter, req *http.Request) {
		err := rc.Sequence(req.Context(), func(transport rcon.Executor) error {
			_, err := (minecraftReplies{transport}).Exec("save-all flush")
			return err
		})
		if err != nil {
			httpjson.Write(w, http.StatusBadGateway, response{Reason: "checkpoint was not acknowledged"})
			return
		}
		httpjson.Write(w, http.StatusOK, response{Outcome: "flushed"})
	})
}

// Vanilla Java 1.21.4 en_us commands.save.* messages. RCON can concatenate
// the two flush messages with no separator.
var minecraftSaveReplies = []caps.QuiesceReply{
	{Command: "save-off", Pattern: `Automatic saving is now disabled|Saving is already turned off`},
	{Command: "save-on", Pattern: `Automatic saving is now enabled|Saving is already turned on`},
	{Command: "save-all flush", Pattern: `(Saving the game \(this may take a moment!\)\s*)?Saved the game`},
}

var minecraftSavePatterns = func() replyPatterns {
	accepted, err := compileReplies(minecraftSaveReplies)
	if err != nil {
		panic(err)
	}
	return accepted
}()

type minecraftReplies struct{ Rcon }

func (m minecraftReplies) Exec(cmd string) (string, error) {
	return checkedReplies{m.Rcon, minecraftSavePatterns}.Exec(cmd)
}

// --- Verified replies ---------------------------------------------------

type replyPatterns map[string]*regexp.Regexp

// compileReplies anchors each pattern to the whole reply. A success message
// embedded in an error, or a reply to the opposite command, is never accepted.
func compileReplies(replies []caps.QuiesceReply) (replyPatterns, error) {
	accepted := make(replyPatterns, len(replies))
	for _, reply := range replies {
		// Compile the pattern alone first: an unbalanced group must not close
		// the anchored one.
		if _, err := regexp.Compile(reply.Pattern); err != nil {
			return nil, fmt.Errorf("reply pattern of %q: %w", reply.Command, err)
		}
		re, err := regexp.Compile(`\A(?:` + reply.Pattern + `)\z`)
		if err != nil {
			return nil, fmt.Errorf("reply pattern of %q: %w", reply.Command, err)
		}
		if re.MatchString("") {
			return nil, fmt.Errorf("reply pattern of %q accepts an empty reply", reply.Command)
		}
		accepted[reply.Command] = re
	}
	return accepted, nil
}

func (p replyPatterns) cover(sequences ...[]string) error {
	for _, sequence := range sequences {
		for _, cmd := range sequence {
			if p[cmd] == nil {
				return fmt.Errorf("no reply declared for %q", cmd)
			}
		}
	}
	return nil
}

// checkedReplies fails a command whose reply is not the accepted one.
type checkedReplies struct {
	Rcon
	accepted replyPatterns
}

func (c checkedReplies) Exec(cmd string) (string, error) {
	reply, err := c.Rcon.Exec(cmd)
	if err != nil {
		return "", err
	}
	if re := c.accepted[cmd]; re == nil || !re.MatchString(strings.TrimSpace(reply)) {
		return "", fmt.Errorf("game did not acknowledge %q", cmd)
	}
	return reply, nil
}

type verifiedSequence struct {
	declaredQuiescer
	accepted replyPatterns
}

func (v verifiedSequence) Quiesce(rc Rcon) error {
	return v.declaredQuiescer.Quiesce(checkedReplies{rc, v.accepted})
}

func (v verifiedSequence) Unquiesce(rc Rcon) error {
	return v.declaredQuiescer.Unquiesce(checkedReplies{rc, v.accepted})
}

// --- Declared (module-driven) ------------------------------------------

type declaredQuiescer struct {
	quiesce       []string
	unquiesce     []string
	failRE        *regexp.Regexp
	rollbackFirst bool
}

// newDeclaredQuiescer compiles the declared sequences. An invalid
// FailurePattern is logged and ignored — the commands still run, the
// output check just can't.
func newDeclaredQuiescer(spec *caps.Quiesce) declaredQuiescer {
	q := declaredQuiescer{quiesce: spec.Quiesce, unquiesce: spec.Unquiesce}
	if spec.FailurePattern != "" {
		re, err := regexp.Compile("(?i)" + spec.FailurePattern)
		if err != nil {
			slog.Warn("invalid quiesce failurePattern; output check disabled", "err", err)
		} else {
			q.failRE = re
		}
	}
	return q
}

func (declaredQuiescer) Supported() bool { return true }

func (q declaredQuiescer) Quiesce(rc Rcon) error {
	for i, cmd := range q.quiesce {
		out, err := rc.Exec(cmd)
		if err == nil && q.failRE != nil && q.failRE.MatchString(out) {
			err = fmt.Errorf("quiesce command %q reported failure", cmd)
		}
		if err != nil {
			// A timed-out save-off may already have reached the game.
			// The verified save-on contract accepts "already on" on retry.
			if i > 0 || q.rollbackFirst {
				_ = q.Unquiesce(rc)
			}
			return err
		}
	}
	return nil
}

func (q declaredQuiescer) Unquiesce(rc Rcon) error {
	var firstErr error
	for _, cmd := range q.unquiesce {
		out, err := rc.Exec(cmd)
		if err == nil && q.failRE != nil && q.failRE.MatchString(out) {
			err = fmt.Errorf("unquiesce command %q reported failure", cmd)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// --- Default ----------------------------------------------------------

type unsupportedQuiescer struct{}

func (unsupportedQuiescer) Supported() bool      { return false }
func (unsupportedQuiescer) Quiesce(Rcon) error   { return nil }
func (unsupportedQuiescer) Unquiesce(Rcon) error { return nil }
