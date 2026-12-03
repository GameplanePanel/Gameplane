package ws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type rosterEntry struct {
	DisplayName string            `json:"displayName,omitempty"`
	SteamID     string            `json:"steamId,omitempty"`
	Faction     string            `json:"faction,omitempty"`
	Name        string            `json:"name,omitempty"`
	UUID        string            `json:"uuid,omitempty"`
	Reason      string            `json:"reason,omitempty"`
	Source      string            `json:"source,omitempty"`
	Targets     map[string]string `json:"targets,omitempty"`
}
type rosterSnapshot struct {
	Online       *int            `json:"online,omitempty"`
	Max          *int            `json:"max,omitempty"`
	Players      []string        `json:"players"`
	Entries      []rosterEntry   `json:"entries,omitempty"`
	Capabilities map[string]bool `json:"capabilities,omitempty"`
}
type gameResponse struct {
	bufferedResponse
	overflow bool
}

func (b *gameResponse) Write(p []byte) (int, error) {
	if b.body.Len()+len(p) > 2<<20 {
		b.overflow = true
		return 0, errors.New("game response too large")
	}
	return b.body.Write(p)
}
func gameResult(req *http.Request, handler http.HandlerFunc) (*gameResponse, bool) {
	out := &gameResponse{bufferedResponse: bufferedResponse{header: make(http.Header), status: http.StatusOK}}
	handler(out, req)
	return out, !out.overflow && out.status >= 200 && out.status < 300 && out.header.Get("Content-Encoding") == ""
}

func gameErrorStatus(code int) int {
	if code >= 400 && code <= 599 {
		return code
	}
	return http.StatusBadGateway
}

func gameOperation(ctx context.Context, b access.Binding, action, method, path string, sel sa.Selector) bool {
	r := b.Server.Request(action, sel, sa.Operation{Transport: "HTTP", Name: method + " /servers/{name}" + path})
	return b.Snapshot.Decide(r, b.Server.Gates(ctx)).Status == access.Permitted
}

func gameTarget(b access.Binding) [3]string {
	t := b.Server.Target
	return [3]string{t.RegistrationUID, t.NamespaceUID, t.UID}
}

var platformID = regexp.MustCompile(`(?i)^(?:[0-9]{5,}|steam_[0-9]:[0-9]:[0-9]+|\[u:[0-9]+:[0-9]+\]|[a-f0-9]{32,64}|[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12})$`)

func projectPlayer(ctx context.Context, b access.Binding, entry rosterEntry, ident, banDetails bool, actions []string) (rosterEntry, string) {
	target := entry.Name
	if entry.SteamID != "" {
		target = entry.SteamID
	}
	if target == "" {
		target = entry.UUID
	}
	display := entry.DisplayName
	if display == "" {
		display = entry.Name
	}
	if display == "" {
		display = target
	}
	if !ident && (display == entry.SteamID || display == entry.UUID || platformID.MatchString(display)) {
		display = "Player"
	}
	out := rosterEntry{Name: display, DisplayName: display}
	if ident {
		out.SteamID = entry.SteamID
		out.UUID = entry.UUID
		out.Faction = entry.Faction
	}
	if banDetails {
		out.Reason = entry.Reason
		out.Source = entry.Source
	}
	if target != "" {
		for _, action := range actions {
			if out.Targets == nil {
				out.Targets = map[string]string{}
			}
			out.Targets[action] = auth.PlayerReference(ctx, b.Snapshot.UserID, gameTarget(b), action, target, time.Now().Add(time.Minute).Unix())
		}
	}
	return out, target
}

func (p *proxy) roster(req *http.Request) (rosterSnapshot, bool) {
	var roster rosterSnapshot
	get := req.Clone(req.Context())
	get.Method = http.MethodGet
	get.Body = http.NoBody
	get.ContentLength = 0
	buf, ok := gameResult(get, p.httpProxy("/players"))
	if !ok {
		return roster, false
	}
	data := buf.body.Bytes()
	if p.playerNames != nil {
		if hydrated, ok := hydratePlayers(req.Context(), p.playerNames, data); ok {
			data = hydrated
		}
	}
	if json.Unmarshal(data, &roster) != nil || roster.Online == nil {
		return roster, false
	}
	if len(roster.Entries) == 0 {
		for _, name := range roster.Players {
			roster.Entries = append(roster.Entries, rosterEntry{Name: name})
		}
	}
	return roster, true
}

func (p *proxy) gameHTTP(path string) http.HandlerFunc {
	return p.agentRoute(func(selected *proxy) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			b, scoped := access.ServerFrom(req.Context())
			if !scoped {
				if path == "/players" {
					selected.hydratedPlayers(path)(w, req)
				} else {
					selected.httpProxy(path)(w, req)
				}
				return
			}
			if b.Server.Target.UID != selected.remoteUID {
				http.NotFound(w, req)
				return
			}
			if req.Method == http.MethodPost {
				selected.moderate(w, req, b, path)
				return
			}
			ctx := req.Context()
			can := func(id string) bool { return gameOperation(ctx, b, id, "GET", path, sa.Selector{}) }
			empty := func() { http.Error(w, "operation unavailable", http.StatusForbidden) }
			if path == "/players" {
				count, names := can("players.count"), can("players.roster")
				if !count && !names {
					empty()
					return
				}
				data, ok := selected.roster(req)
				if !ok {
					http.Error(w, "player query unavailable", http.StatusBadGateway)
					return
				}
				out := rosterSnapshot{Players: []string{}, Capabilities: map[string]bool{}}
				if count {
					out.Online = data.Online
					out.Max = data.Max
				}
				var actions []string
				for _, verb := range []string{"kick", "ban", "unban"} {
					id := "players." + verb
					out.Capabilities[verb] = (data.Capabilities[verb] || b.Snapshot.MappedModeration(b.Server, id) != "") && gameOperation(ctx, b, id, "POST", "/players/"+verb, sa.Selector{})
					if verb != "unban" && out.Capabilities[verb] {
						actions = append(actions, id)
					}
				}
				out.Capabilities["operators"] = data.Capabilities["operators"] && gameOperation(ctx, b, "players.operators", "GET", "/players/operators", sa.Selector{})
				out.Capabilities["whitelist"] = data.Capabilities["whitelist"] && gameOperation(ctx, b, "allowlist.view", "GET", "/players/whitelist", sa.Selector{})
				if names {
					for _, entry := range data.Entries {
						row, _ := projectPlayer(ctx, b, entry, can("players.identityDetails"), false, actions)
						out.Players = append(out.Players, row.DisplayName)
						out.Entries = append(out.Entries, row)
					}
				}
				writeJSON(w, out)
				return
			}
			if path == "/status" {
				selected.metricResponse(w, req, b)
				return
			}
			id := map[string]string{"/players/banned": "players.bans", "/players/operators": "players.operators", "/players/whitelist": "allowlist.view"}[path]
			if id == "" || !can(id) {
				empty()
				return
			}
			buf, ok := gameResult(req, selected.httpProxy(path))
			if !ok {
				http.Error(w, "listing unavailable", http.StatusBadGateway)
				return
			}
			if path == "/players/whitelist" {
				var names []string
				if json.Unmarshal(buf.body.Bytes(), &names) != nil {
					http.Error(w, "invalid listing", http.StatusBadGateway)
					return
				}
				ident := can("players.identityDetails")
				actions := []string{}
				if gameOperation(ctx, b, "allowlist.remove", "POST", "/players/whitelist/remove", sa.Selector{}) {
					actions = append(actions, "allowlist.remove")
				}
				entries := make([]rosterEntry, 0, len(names))
				for i, name := range names {
					row, _ := projectPlayer(ctx, b, rosterEntry{Name: name}, ident, false, actions)
					names[i] = row.DisplayName
					entries = append(entries, row)
				}
				if req.URL.Query().Get("projection") == "entries" {
					writeJSON(w, entries)
				} else {
					writeJSON(w, names)
				}
				return
			}
			var raw []rosterEntry
			if json.Unmarshal(buf.body.Bytes(), &raw) != nil {
				http.Error(w, "invalid listing", http.StatusBadGateway)
				return
			}
			out := []rosterEntry{}
			var actions []string
			if path == "/players/banned" && gameOperation(ctx, b, "players.unban", "POST", "/players/unban", sa.Selector{}) {
				actions = []string{"players.unban"}
			}
			for _, e := range raw {
				row, _ := projectPlayer(ctx, b, e, can("players.identityDetails"), can("players.banDetails"), actions)
				out = append(out, row)
			}
			writeJSON(w, out)
		}
	})
}

func (p *proxy) metricResponse(w http.ResponseWriter, req *http.Request, b access.Binding) {
	selected := map[string]bool{}
	for _, id := range b.Server.MetricIDs() {
		if gameOperation(req.Context(), b, "metrics.view", "GET", "/status", sa.Selector{Field: id}) {
			selected[id] = true
		}
	}
	if len(selected) == 0 {
		http.Error(w, "no visible readouts", http.StatusForbidden)
		return
	}
	buf, ok := gameResult(req, p.httpProxy("/status"))
	type metric struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName,omitempty"`
		Value       string `json:"value"`
		Unit        string `json:"unit,omitempty"`
	}
	var values []metric
	if !ok || json.Unmarshal(buf.body.Bytes(), &values) != nil {
		http.Error(w, "readouts unavailable", http.StatusBadGateway)
		return
	}
	out := []metric{}
	for _, value := range values {
		if selected[value.ID] {
			out = append(out, value)
		}
	}
	writeJSON(w, out)
}

type moderationRequest struct {
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason,omitempty"`
	Target string `json:"target,omitempty"`
}

func (m moderationRequest) hasOneTarget() bool {
	return (m.Name != "") != (m.Target != "")
}

func (p *proxy) moderate(w http.ResponseWriter, req *http.Request, b access.Binding, path string) {
	id := map[string]string{"/players/kick": "players.kick", "/players/ban": "players.ban", "/players/unban": "players.unban", "/players/whitelist/add": "allowlist.add", "/players/whitelist/remove": "allowlist.remove"}[path]
	if id == "" || !gameOperation(req.Context(), b, id, "POST", path, sa.Selector{}) {
		http.Error(w, "operation unavailable", http.StatusForbidden)
		return
	}
	var body moderationRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || !body.hasOneTarget() {
		http.Error(w, "invalid player target", http.StatusBadRequest)
		return
	}
	if mapped := b.Snapshot.MappedModeration(b.Server, id); mapped != "" {
		params := map[string]string{}
		if body.Name != "" {
			params["player"] = body.Name
		} else {
			params["target"] = body.Target
		}
		if body.Reason != "" {
			params["reason"] = body.Reason
		}
		raw, err := json.Marshal(actionRunReq{ID: mapped, Params: params})
		if err != nil {
			http.Error(w, "invalid moderation request", http.StatusBadRequest)
			return
		}
		req.Body = io.NopCloser(bytes.NewReader(raw))
		req.ContentLength = int64(len(raw))
		p.runActionFor(w, req, id)
		return
	}
	if strings.HasPrefix(id, "players.") {
		target, ok := p.currentTarget(req, b, id, body)
		if !ok {
			http.Error(w, "player target unavailable", http.StatusForbidden)
			return
		}
		body.Name = target
	} else if id == "allowlist.remove" {
		name, ok := p.allowlistTarget(req, b, body)
		if !ok {
			http.Error(w, "allowlist target unavailable", http.StatusForbidden)
			return
		}
		body.Name = name
	} else if body.Target != "" || platformID.MatchString(body.Name) && !gameOperation(req.Context(), b, "players.identityDetails", "GET", "/players/whitelist", sa.Selector{}) {
		http.Error(w, "invalid allowlist target", http.StatusBadRequest)
		return
	}
	body.Target = ""
	encoded, err := json.Marshal(body)
	if err != nil {
		http.Error(w, "invalid player target", http.StatusBadRequest)
		return
	}
	req.Body = io.NopCloser(bytes.NewReader(encoded))
	req.ContentLength = int64(len(encoded))
	buf, ok := gameResult(req, p.httpProxy(path))
	if !ok {
		http.Error(w, "moderation unavailable", gameErrorStatus(buf.status))
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (p *proxy) allowlistTarget(req *http.Request, b access.Binding, body moderationRequest) (string, bool) {
	ctx := req.Context()
	get := req.Clone(ctx)
	get.Method = http.MethodGet
	get.Body = http.NoBody
	get.ContentLength = 0
	result, ok := gameResult(get, p.httpProxy("/players/whitelist"))
	var entries []string
	if !ok || json.Unmarshal(result.body.Bytes(), &entries) != nil {
		return "", false
	}
	ident := gameOperation(ctx, b, "players.identityDetails", "GET", "/players/whitelist", sa.Selector{})
	selected := ""
	matches := 0
	for _, raw := range entries {
		if body.Target != "" && auth.MatchesPlayerReference(ctx, b.Snapshot.UserID, gameTarget(b), "allowlist.remove", raw, body.Target) ||
			body.Target == "" && body.Name == raw && (ident || !platformID.MatchString(raw)) {
			selected = raw
			matches++
		}
	}
	return selected, matches == 1
}

func (p *proxy) currentTarget(req *http.Request, b access.Binding, id string, body moderationRequest) (string, bool) {
	ctx := req.Context()
	list := "/players"
	var entries []rosterEntry
	if id == "players.unban" {
		list = "/players/banned"
		get := req.Clone(ctx)
		get.Method = http.MethodGet
		get.Body = http.NoBody
		get.ContentLength = 0
		buf, ok := gameResult(get, p.httpProxy(list))
		if !ok || json.Unmarshal(buf.body.Bytes(), &entries) != nil {
			return "", false
		}
	} else {
		data, ok := p.roster(req)
		if !ok || *data.Online < 0 {
			return "", false
		}
		entries = data.Entries
	}
	ident := gameOperation(ctx, b, "players.identityDetails", "GET", list, sa.Selector{})
	matches := 0
	var target string
	for _, entry := range entries {
		row, raw := projectPlayer(ctx, b, entry, ident, false, nil)
		if raw == "" {
			continue
		}
		if body.Target != "" && auth.MatchesPlayerReference(ctx, b.Snapshot.UserID, gameTarget(b), id, raw, body.Target) || body.Target == "" && body.Name == row.DisplayName && body.Name != "Player" {
			target = raw
			matches++
		}
		// A hidden but live identity cannot be treated as an offline name.
		if id == "players.ban" && raw == body.Name && !gameOperation(ctx, b, "players.roster", "GET", "/players", sa.Selector{}) {
			return "", false
		}
	}
	if matches == 1 && id == "players.ban" && !gameOperation(ctx, b, "players.roster", "GET", "/players", sa.Selector{}) {
		return "", false
	}
	if matches == 0 && id == "players.ban" && body.Target == "" && body.Name != "Player" && !platformID.MatchString(body.Name) {
		return body.Name, true
	}
	return target, matches == 1
}
