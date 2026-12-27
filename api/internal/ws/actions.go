package ws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	"github.com/GameplanePanel/gameplane/gameaction"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// actionsBodyLimit caps the /actions/run request body — plenty for an
// action id plus a handful of string params, matching the agent's own cap
// for the same endpoint shape (agent/internal/actions/actions.go).
const actionsBodyLimit = 16 << 10

// errUnknownAction covers both "no such action id" and "this server has no
// template" (so no actions can exist at all) — both mean the same thing to
// the caller: the action can't be run.
var errUnknownAction = errors.New("unknown action")

// stdinWriter is the subset of *kube.Client's behavior the stdin action
// branch needs, extracted so tests can inject a fake instead of attaching
// to a real pod.
type stdinWriter interface {
	WriteStdinLines(ctx context.Context, ns, pod, container string, lines []string, capture bool) (string, error)
}

type actionRunReq struct {
	ID         string            `json:"id"`
	Definition string            `json:"definition,omitempty"`
	Params     map[string]string `json:"params,omitempty"`
}

type actionRunResp struct {
	OK  bool   `json:"ok"`
	Raw string `json:"raw,omitempty"`
}

// runAction handles POST /servers/{name}/actions/run. Actions run over
// either RCON (proxied to the agent, unchanged from before this handler
// existed) or stdin (pod-attach, executed here directly) — see
// resolveTransport. The API is a trust boundary in its own right: stdin
// actions call gameaction.Resolve before rendering, exactly like the
// agent does for RCON actions, so validation is never skipped just
// because a UI layer already checked.
func (p *proxy) runAction(w http.ResponseWriter, req *http.Request) {
	p.runActionFor(w, req, "")
}

func (p *proxy) runActionFor(w http.ResponseWriter, req *http.Request, common string) {
	if p.k == nil {
		http.Error(w, "kube client not configured", http.StatusServiceUnavailable)
		return
	}
	b, scoped := access.ServerFrom(req.Context())
	if !p.matchesSelection(req) || !scoped && access.RuntimeFrom(req.Context()) != nil || scoped && (p.remoteUID == "" || p.remoteUID != b.Server.Target.UID) {
		http.NotFound(w, req)
		return
	}
	name := chi.URLParam(req, "name")
	ns, err := scope.Resolve(req)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, actionsBodyLimit))
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("body too large"))
		return
	}
	_ = req.Body.Close()

	var body actionRunReq
	if !strictjson.UniqueFields(json.NewDecoder(bytes.NewReader(raw))) || json.Unmarshal(raw, &body) != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid json body"))
		return
	}
	if body.ID == "" {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("id is required"))
		return
	}
	// Restore the body so the rcon branch below can forward the exact same
	// bytes to the agent proxy (httpProxy reads req.Body itself) — reading
	// it above, to find the action and its transport, would otherwise
	// leave req.Body drained for that second read.
	req.Body = io.NopCloser(bytes.NewReader(raw))

	var server, tmpl *unstructured.Unstructured
	if scoped {
		server, err = p.k.GetServer(req.Context(), ns, name)
		if err == nil {
			tmpl, err = p.k.EffectiveGameTemplate(req.Context(), server)
		}
	} else {
		server, tmpl, err = p.k.LoadServerAndTemplate(req.Context(), ns, name)
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if p.remoteUID != "" && string(server.GetUID()) != p.remoteUID {
		http.NotFound(w, req)
		return
	}
	if tmpl == nil {
		httperr.WriteCode(w, req, http.StatusNotFound, errUnknownAction)
		return
	}

	action, ok := findAction(tmpl, body.ID)
	if !ok {
		httperr.WriteCode(w, req, http.StatusNotFound, errUnknownAction)
		return
	}

	actionTransport, _ := action["transport"].(string)
	rconProtocol, _, _ := unstructured.NestedString(tmpl.Object, "spec", "rcon", "protocol")
	transport := resolveTransport(actionTransport, rconProtocol)
	if !scoped && transport == "rcon" {
		p.httpProxy("/actions/run")(w, req)
		return
	}

	var guard *actionAuthorization
	if scoped {
		guard = &actionAuthorization{
			binding: b, template: tmpl, common: common,
			request: b.Server.Request("actions.run", sa.Selector{ActionID: body.ID}, access.Projection("actions.run")),
		}
		guard.shortcut, ok = guard.allowed(req.Context(), b)
		if !ok {
			http.Error(w, "command unavailable", http.StatusForbidden)
			return
		}
		if !guard.shortcut {
			guard.effect, _ = b.Server.NamedCommand(body.ID)
		}
		switch guard.effect {
		case "players.count":
			if len(body.Params) != 0 {
				http.Error(w, "invalid command parameters", http.StatusBadRequest)
				return
			}
		case "players.kick", "players.ban", "players.unban":
			if !p.preparePlayerAction(w, req, b, guard.effect, body.Params) {
				return
			}
		}
	}

	params := actionParams(action)
	resolved, err := gameaction.Resolve(params, body.Params)
	if err != nil {
		if scoped {
			http.Error(w, "invalid command parameters", http.StatusBadRequest)
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, err)
		return
	}
	var lines []string
	if transport == "stdin" || guard != nil && guard.shortcut {
		// Resolve fills every declared parameter, including optional ones.
		// A shortcut must never silently ignore an extra target or argument.
		if guard != nil && guard.shortcut {
			for name := range body.Params {
				if _, known := resolved[name]; !known {
					http.Error(w, "invalid command parameters", http.StatusBadRequest)
					return
				}
			}
		}
		lines = renderActionLines(w, req, action, resolved)
		if len(lines) == 0 {
			return
		}
		// A classified command already carries its exact effects. For a
		// native template, also check verbs supplied by parameters.
		if guard != nil && guard.shortcut {
			if _, classified := b.Server.NamedCommand(body.ID); !classified {
				guard.lines = lines
			}
		}
	}
	if transport == "stdin" {
		p.runStdinAction(w, req, ns, name, lines, guard)
		return
	}
	if transport != "rcon" || guard == nil || !guard.current(req.Context()) {
		http.Error(w, "command unavailable", http.StatusForbidden)
		return
	}
	body.Definition = gameaction.Definition(actionCommands(action), params)
	data, err := json.Marshal(body)
	if err != nil {
		http.Error(w, "invalid command", http.StatusBadRequest)
		return
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.ContentLength = int64(len(data))
	p.runScopedRCONAction(w, req, action, guard)
}

func (p *proxy) runScopedRCONAction(w http.ResponseWriter, req *http.Request, action map[string]any, guard *actionAuthorization) {
	result, ok := gameResult(req, p.httpProxy("/scoped/actions/run"))
	if !ok {
		http.Error(w, "command unavailable", gameErrorStatus(result.status))
		return
	}
	if guard.shortcut || guard.effect == "players.count" {
		if !guard.current(req.Context()) {
			http.Error(w, "command unavailable", http.StatusForbidden)
			return
		}
	}
	data := result.body.Bytes()
	if guard.shortcut {
		var reply actionRunResp
		if !strictjson.Decode(data, &reply) || !reply.OK {
			http.Error(w, "command unavailable", http.StatusBadGateway)
			return
		}
		writeJSON(w, reply)
		return
	}
	if guard.effect == "players.count" {
		count := vintageStoryPlayerCount(data)
		if count == "" {
			http.Error(w, "player query unavailable", http.StatusBadGateway)
			return
		}
		writeJSON(w, actionRunResp{OK: true, Raw: count})
		return
	}
	command, _ := action["command"].(string)
	writeJSON(w, scopedActionReply(command, data))
}

// The first decision pins the command, transport and authorization path.
// A newly acquired named grant cannot release a pending console reply.
type actionAuthorization struct {
	binding  access.Binding
	template *unstructured.Unstructured
	request  access.Request
	common   string
	effect   string
	shortcut bool
	lines    []string
}

func (a *actionAuthorization) allowed(ctx context.Context, b access.Binding) (shortcut, allowed bool) {
	id := a.request.Selector.ActionID
	if !b.Server.SameCommand(a.template, id) {
		return false, false
	}
	if a.common != "" {
		verb := strings.TrimPrefix(a.common, "players.")
		return false, b.Snapshot.MappedModeration(b.Server, a.common) == id &&
			gameOperation(ctx, b, a.common, "POST", "/players/"+verb, sa.Selector{})
	}
	d := b.Snapshot.Decide(a.request, b.Server.Gates(ctx))
	return d.ConsoleShortcut, d.Status == access.Permitted
}

func (a *actionAuthorization) current(ctx context.Context) bool {
	b, ok := refreshGameBinding(ctx, a.binding, a.effect)
	if !ok {
		return false
	}
	shortcut, ok := a.allowed(ctx, b)
	return ok && shortcut == a.shortcut && (!shortcut || !b.Snapshot.BlocksConsoleLines(a.lines))
}

func (p *proxy) preparePlayerAction(w http.ResponseWriter, req *http.Request, b access.Binding, effect string, params map[string]string) bool {
	body := moderationRequest{Name: params["player"], Target: params["target"]}
	if !body.hasOneTarget() {
		http.Error(w, "invalid player target", http.StatusBadRequest)
		return false
	}
	target, ok := p.currentTarget(req, b, effect, body, false)
	if !ok {
		http.Error(w, "target unavailable", http.StatusForbidden)
		return false
	}
	delete(params, "target")
	params["player"] = target
	return true
}

// resolveTransport picks how an action's commands reach the game: the
// action's own Transport if set, else "rcon" when the template declares a
// usable RCON protocol, else "stdin" (pod-attach) — so a pty-console game
// that declares no RCON (e.g. Terraria) can still carry actions.
func resolveTransport(actionTransport, rconProtocol string) string {
	if actionTransport != "" {
		return actionTransport
	}
	if rconProtocol != "" && rconProtocol != "none" {
		return "rcon"
	}
	return "stdin"
}

// findAction looks up one entry of spec.capabilities.actions by id.
func findAction(tmpl *unstructured.Unstructured, id string) (map[string]any, bool) {
	actions, found, err := unstructured.NestedSlice(tmpl.Object, "spec", "capabilities", "actions")
	if !found || err != nil {
		return nil, false
	}
	for _, raw := range actions {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if actionID, _ := m["id"].(string); actionID != "" && actionID == id {
			return m, true
		}
	}
	return nil, false
}

// actionParams reads an action's declared params[] into the shared
// gameaction.Param shape (mirrors agent/internal/actions.go's
// toGameactionParams, adapted for the unstructured CRD read here instead
// of the agent's typed caps.ActionParam).
func actionParams(action map[string]any) []gameaction.Param {
	raw, _ := action["params"].([]any)
	out := make([]gameaction.Param, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		p := gameaction.Param{
			Name:        strField(m, "name"),
			DisplayName: strField(m, "displayName"),
			Description: strField(m, "description"),
			Type:        strField(m, "type"),
			Default:     strField(m, "default"),
			Required:    boolField(m, "required"),
		}
		if enumRaw, ok := m["enum"].([]any); ok {
			for _, e := range enumRaw {
				if s, ok := e.(string); ok {
					p.Enum = append(p.Enum, s)
				}
			}
		}
		out = append(out, p)
	}
	return out
}

func strField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func boolField(m map[string]any, key string) bool {
	b, _ := m[key].(bool)
	return b
}

// actionCommands returns an action's command sequence: Commands in order
// if declared (non-empty), else the single Command — mirroring the CRD's
// command/commands xor (operator/api/v1alpha1/gametemplate_types.go).
func actionCommands(action map[string]any) []string {
	if rawList, ok := action["commands"].([]any); ok && len(rawList) > 0 {
		out := make([]string, 0, len(rawList))
		for _, r := range rawList {
			if s, ok := r.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	if cmd, ok := action["command"].(string); ok && cmd != "" {
		return []string{cmd}
	}
	return nil
}

// Render the entire sequence before any side effect, including for console
// shortcuts whose actual parameters can select a blocked operation.
func renderActionLines(w http.ResponseWriter, req *http.Request, action map[string]any, resolved map[string]string) []string {
	id, _ := action["id"].(string)
	rawCommands := actionCommands(action)
	lines := make([]string, 0, len(rawCommands))
	for i, c := range rawCommands {
		cmd, err := gameaction.Compile(fmt.Sprintf("%s[%d]", id, i), c)
		if err != nil {
			// A bad template is a module/CRD authoring bug, not caller
			// input — httperr.WriteCode scrubs >=500 bodies, so the
			// template source never leaks to the client.
			httperr.WriteCode(w, req, http.StatusInternalServerError,
				fmt.Errorf("compile action %s command: %w", id, err))
			return nil
		}
		rendered, err := cmd.Render(resolved)
		if err != nil {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("could not render action command"))
			return nil
		}
		if rendered == "" {
			httperr.WriteCode(w, req, http.StatusUnprocessableEntity, errors.New("action produced an empty command"))
			return nil
		}
		lines = append(lines, rendered)
	}
	if len(lines) == 0 {
		httperr.WriteCode(w, req, http.StatusUnprocessableEntity, errors.New("action declares no commands"))
		return nil
	}
	return lines
}

// Only a live console authorization can request terminal output. Delegated
// commands receive an acknowledgement even if the transport supplies text.
func (p *proxy) runStdinAction(w http.ResponseWriter, req *http.Request, ns, name string, lines []string, guard *actionAuthorization) {
	pod := name + "-0"
	var podUID string
	if p.remoteUID != "" {
		owned, err := serverPodForUID(req.Context(), p.k, ns, name, p.remoteUID)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		pod, podUID = owned.Name, string(owned.UID)
	}
	if guard != nil && !guard.current(req.Context()) {
		http.Error(w, "command unavailable", http.StatusForbidden)
		return
	}
	capture := guard != nil && guard.shortcut
	output, err := p.stdin.WriteStdinLines(req.Context(), ns, pod, "game", lines, capture)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadGateway,
			fmt.Errorf("write stdin to pod %s/%s: %w", ns, pod, err))
		return
	}
	reply := actionRunResp{OK: true}
	if capture && output != "" {
		live, err := serverPodForUID(req.Context(), p.k, ns, name, p.remoteUID)
		if err != nil || podUID == "" || string(live.UID) != podUID || !guard.current(req.Context()) {
			http.Error(w, "command unavailable", http.StatusForbidden)
			return
		}
		reply.Raw = strings.TrimSpace(output)
	}
	writeJSON(w, reply)
}

var vintageStoryCountLine = regexp.MustCompile(`(?m)^[ \t]*Players online: ([0-9]+) / ([0-9]+)[ \t]*\r?$`)

// Vintage Story's stats reply also contains private server information. Return
// only the same two numbers as the anonymous /players projection.
func vintageStoryPlayerCount(body []byte) string {
	var ack actionRunResp
	if !strictjson.Decode(body, &ack) || !ack.OK {
		return ""
	}
	matches := vintageStoryCountLine.FindAllStringSubmatch(ack.Raw, 2)
	if len(matches) != 1 {
		return ""
	}
	online, err := strconv.Atoi(matches[0][1])
	maximum, maxErr := strconv.Atoi(matches[0][2])
	if err != nil || maxErr != nil {
		return ""
	}
	return fmt.Sprintf("Players online: %d / %d", online, maximum)
}

func scopedActionReply(command string, body []byte) actionRunResp {
	response := actionRunResp{OK: true}
	var ack actionRunResp
	if command == "save-all flush" && json.Unmarshal(body, &ack) == nil && ack.OK {
		reply := strings.TrimSpace(ack.Raw)
		reply = strings.TrimSpace(strings.TrimPrefix(reply, "Saving the game (this may take a moment!)"))
		if reply == "Saved the game" {
			response.Raw = reply
		}
	}
	return response
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(body)
}
