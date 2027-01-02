package ws

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	"github.com/GameplanePanel/gameplane/gameaction"
)

// stdinWriter is the subset of *kube.Client's behavior the stdin action
// branch needs, extracted so tests can inject a fake instead of attaching
// to a real pod.
type stdinWriter interface {
	WriteStdinLines(ctx context.Context, ns, pod, container string, lines []string, capture bool) (string, error)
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
		if err != nil || podUID == "" || string(live.UID) != podUID {
			http.Error(w, "command unavailable", http.StatusForbidden)
			return
		}
		reply.Raw = strings.TrimSpace(output)
	}
	// A silent command still returns an acknowledgement. Recheck the
	// selected authority even when this caller cannot read terminal output.
	if guard != nil && !guard.current(req.Context()) {
		http.Error(w, "command unavailable", http.StatusForbidden)
		return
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
