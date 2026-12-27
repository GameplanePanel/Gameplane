// Package actions runs module-declared operator actions over RCON.
//
// A GameTemplate declares actions in spec.capabilities.actions[]; the
// operator serializes them into GAMEPLANE_CAPABILITIES and the agent
// interprets them here. Each action carries a Go text/template Command
// rendered with the user-supplied parameters and sent to the game over
// RCON, so modules add new buttons to the dashboard without any agent
// code change.
package actions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	"github.com/GameplanePanel/gameplane/agent/internal/rcon"
	"github.com/GameplanePanel/gameplane/gameaction"
)

// Rcon is the slice of *rcon.Client we use. An interface so tests can
// swap in a recording fake.
type Rcon interface {
	Exec(cmd string) (string, error)
}

type handler struct {
	rc      Rcon
	game    string
	actions map[string]*compiled
}

// compiled is one action whose command template(s) parsed successfully at
// mount time. cmds holds the sequence in run order — a single-element
// slice for the common Command case, or one entry per Commands step. A
// malformed template in ANY step drops the whole action (logged) so one
// bad declaration can't take down the whole action surface.
type compiled struct {
	spec caps.ServerAction
	cmds []*gameaction.Command
}

// Mount registers POST /actions/run. specs is the module's declared
// actions (nil/empty when the template declares none).
func Mount(r chi.Router, rc Rcon, game string, specs []caps.ServerAction) {
	h := &handler{rc: rc, game: game, actions: compile(specs)}
	r.Post("/actions/run", func(w http.ResponseWriter, req *http.Request) { h.run(w, req, false) })
	r.Post("/scoped/actions/run", func(w http.ResponseWriter, req *http.Request) { h.run(w, req, true) })
}

func compile(specs []caps.ServerAction) map[string]*compiled {
	out := make(map[string]*compiled, len(specs))
	seen := make(map[string]bool, len(specs))
	for _, s := range specs {
		if s.ID == "" {
			continue
		}
		if seen[s.ID] {
			delete(out, s.ID)
			continue
		}
		seen[s.ID] = true
		var raw []string
		switch {
		case len(s.Commands) > 0:
			raw = s.Commands
		case s.Command != "":
			raw = []string{s.Command}
		default:
			continue
		}

		cmds := make([]*gameaction.Command, 0, len(raw))
		bad := false
		for i, c := range raw {
			cmd, err := gameaction.Compile(fmt.Sprintf("%s[%d]", s.ID, i), c)
			if err != nil {
				slog.Warn("invalid action command template; action disabled",
					"action", s.ID, "err", err)
				bad = true
				break
			}
			cmds = append(cmds, cmd)
		}
		if bad {
			continue
		}
		out[s.ID] = &compiled{spec: s, cmds: cmds}
	}
	return out
}

// toGameactionParams adapts the agent's caps.ActionParam declarations to
// gameaction.Param, the shared shape Resolve validates against.
func toGameactionParams(ps []caps.ActionParam) []gameaction.Param {
	out := make([]gameaction.Param, len(ps))
	for i, p := range ps {
		out[i] = gameaction.Param{
			Name:        p.Name,
			DisplayName: p.DisplayName,
			Description: p.Description,
			Type:        p.Type,
			Default:     p.Default,
			Enum:        p.Enum,
			Required:    p.Required,
		}
	}
	return out
}

type runReq = gameaction.Request

type runResp struct {
	OK  bool   `json:"ok"`
	Raw string `json:"raw,omitempty"`
}

func (h *handler) run(w http.ResponseWriter, req *http.Request, scoped bool) {
	var body runReq
	input := http.MaxBytesReader(w, req.Body, 16<<10)
	var valid bool
	if scoped {
		if raw, err := io.ReadAll(input); err == nil {
			body, valid = gameaction.DecodeScopedRequest(raw)
		}
	} else {
		dec := json.NewDecoder(input)
		valid = dec.Decode(&body) == nil && errors.Is(dec.Decode(new(any)), io.EOF)
	}
	if !valid {
		httpjson.Error(w, http.StatusBadRequest, "invalid json body")
		return
	}
	act, ok := h.actions[body.ID]
	if !ok {
		httpjson.Error(w, http.StatusNotFound, "unknown action")
		return
	}

	specParams := toGameactionParams(act.spec.Params)
	resolve := gameaction.Resolve
	if scoped {
		steps := act.spec.Commands
		if len(steps) == 0 {
			steps = []string{act.spec.Command}
		}
		if body.Definition == "" || body.Definition != gameaction.Definition(steps, specParams) ||
			(act.spec.Transport != "" && act.spec.Transport != "rcon") {
			httpjson.Error(w, http.StatusConflict, "command implementation changed")
			return
		}
		resolve = gameaction.ResolveScoped
	}
	params, err := resolve(specParams, body.Params)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, err.Error())
		return
	}

	// Render the complete sequence before sending any effects. A later
	// malformed step must not leave a partially applied operation.
	commands := make([]string, 0, len(act.cmds))
	for _, c := range act.cmds {
		cmd, err := c.Render(params)
		if err != nil {
			slog.Warn("render action command", "action", act.spec.ID, "err", err)
			httpjson.Error(w, http.StatusBadRequest, "could not render action command")
			return
		}
		if cmd == "" {
			httpjson.Error(w, http.StatusUnprocessableEntity, "action produced an empty command")
			return
		}
		commands = append(commands, cmd)
	}
	outputs := make([]string, 0, len(commands))
	for _, cmd := range commands {
		raw, err := rcon.WithContext(req.Context(), h.rc).Exec(cmd)
		if errors.Is(err, rcon.ErrDisabled) {
			httpjson.Error(w, http.StatusNotImplemented, fmt.Sprintf("not supported by %s (no RCON)", h.game))
			return
		}
		if err != nil {
			// RCON errors can echo addresses/passwords from buggy server
			// mods — never reflect them to the client. A mid-sequence
			// failure aborts the remaining steps.
			slog.Warn("action rcon", "action", act.spec.ID, "err", err)
			httpjson.Error(w, http.StatusBadGateway, "upstream unavailable")
			return
		}
		outputs = append(outputs, strings.TrimSpace(raw))
	}
	httpjson.Write(w, http.StatusOK, runResp{OK: true, Raw: strings.Join(outputs, "\n")})
}
