// Package caps mirrors the GameTemplate spec.capabilities schema
// (operator/api/v1alpha1) that the operator serializes into the
// GAMEPLANE_CAPABILITIES env var. The agent interprets these declared
// console commands at runtime, so modules add moderation and quiesce
// support without agent code changes.
package caps

import (
	"encoding/json"
	"fmt"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Spec is the root capabilities document.
type Spec struct {
	BackupFlush string         `json:"backupFlush,omitempty"`
	Players     *PlayerActions `json:"players,omitempty"`
	Quiesce     *Quiesce       `json:"quiesce,omitempty"`
	Lifecycle   *Lifecycle     `json:"lifecycle,omitempty"`
	Actions     []ServerAction `json:"actions,omitempty"`
	Status      *Status        `json:"status,omitempty"`
	Mods        *Mods          `json:"mods,omitempty"`
}

// Lifecycle declares command sequences the agent runs over RCON to drive
// graceful lifecycle transitions (currently the in-game stop sequence).
type Lifecycle struct {
	// Stop runs, in order, to shut the game down cleanly before the
	// operator scales the server to zero (e.g. ["stop"] for Minecraft).
	Stop []string `json:"stop"`
}

// ServerAction mirrors GameTemplate spec.capabilities.actions[]: a named
// operator action whose Command (a Go text/template rendered with
// .Params) is sent over RCON.
type ServerAction struct {
	ID          string        `json:"id"`
	DisplayName string        `json:"displayName,omitempty"`
	Description string        `json:"description,omitempty"`
	Icon        string        `json:"icon,omitempty"`
	Command     string        `json:"command"`
	Commands    []string      `json:"commands,omitempty"`
	Transport   string        `json:"transport,omitempty"`
	Group       string        `json:"group,omitempty"`
	Params      []ActionParam `json:"params,omitempty"`
	Confirm     bool          `json:"confirm,omitempty"`
	Danger      bool          `json:"danger,omitempty"`
}

// ActionParam is one declared input for a ServerAction.
type ActionParam struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	Description string `json:"description,omitempty"`
	// Type is one of "string", "int", "bool", "enum" (default "string").
	Type     string   `json:"type,omitempty"`
	Default  string   `json:"default,omitempty"`
	Enum     []string `json:"enum,omitempty"`
	Required bool     `json:"required,omitempty"`
}

// Status mirrors spec.capabilities.status: live metrics read over RCON.
type Status struct {
	Metrics []StatusMetric `json:"metrics,omitempty"`
}

// Mods mirrors spec.capabilities.mods: the mod/plugin directory and
// install policy the agent enforces.
type Mods struct {
	Path       string      `json:"path"`
	Extensions []string    `json:"extensions,omitempty"`
	Install    *ModInstall `json:"install,omitempty"`
	// Extract unpacks archive mods (e.g. Thunderstore .zip) into a per-mod
	// folder under Path, so loaders like BepInEx find the contained files.
	Extract bool `json:"extract,omitempty"`
}

// ModInstall configures URL-based mod installs with an SSRF host
// allowlist and a size cap.
type ModInstall struct {
	AllowedHosts []string `json:"allowedHosts"`
	MaxSizeMB    int32    `json:"maxSizeMB,omitempty"`
}

// StatusMetric reads one live readout from an RCON command's output via a
// named-group regex (group "value").
type StatusMetric = sa.StatusMetric

// PerformanceMetric mirrors the optional, explicitly numeric status contract.
type PerformanceMetric = sa.PerformanceMetric

// PlayerActions maps moderation actions to console command templates
// (Go text/template, rendered with .Player and .Reason). Empty actions
// are unsupported.
type PlayerActions struct {
	Kick      string      `json:"kick,omitempty"`
	Ban       string      `json:"ban,omitempty"`
	Unban     string      `json:"unban,omitempty"`
	BanList   *BanList    `json:"banList,omitempty"`
	Whitelist *Whitelist  `json:"whitelist,omitempty"`
	List      *PlayerList `json:"list,omitempty"`
	// Query reads the online player count over a server query protocol
	// instead of the console. The heartbeat prefers it when set.
	Query *PlayerQuery `json:"query,omitempty"`
	// Operators locates the game's operator list on the data mount.
	Operators *OperatorList `json:"operators,omitempty"`
}

// OperatorList mirrors spec.capabilities.players.operators: a JSON file,
// relative to the data mount, that holds an array of objects.
type OperatorList struct {
	File string `json:"file"`
	// NameKey and IDKey default to "name" and "uuid".
	NameKey string `json:"nameKey,omitempty"`
	IDKey   string `json:"idKey,omitempty"`
}

// PlayerQuery mirrors spec.capabilities.players.query: a server query
// protocol, answered inside the pod, that reports the player count.
type PlayerQuery struct {
	// Protocol is the query protocol; "a2s" (Valve's A2S_INFO) is the only one.
	Protocol string `json:"protocol"`
	// Port is the UDP port that answers the query.
	Port int `json:"port"`
}

// BanList reads and parses the game's ban list.
type BanList struct {
	Command string `json:"command"`
	// EntryRegex matches one banned player per line via the named
	// groups "name" (required), "source" and "reason" (optional).
	EntryRegex string `json:"entryRegex"`
}

// PlayerList configures the command that prints the online player
// list and how to parse its output.
type PlayerList struct {
	// Command is the console/RCON command that prints the online players (e.g. "list").
	Command string `json:"command"`
	// EntryRegex optionally extracts one player name per match from the
	// command output (first capture group, or whole match if no group).
	// ^ and $ match per line (multiline mode).
	// When empty the built-in parser is used.
	EntryRegex string `json:"entryRegex"`
}

// Whitelist declares allow-list management commands. Add/Remove are
// text/templates rendered with .Player; List output is parsed by ListRegex.
type Whitelist struct {
	List   string `json:"list"`
	Add    string `json:"add"`
	Remove string `json:"remove"`
	// ListRegex extracts names from the List output. A "names" named group
	// is comma-split; otherwise each line's "name" group is one entry.
	ListRegex string `json:"listRegex"`
}

// Quiesce declares the command sequences run around a backup snapshot.
type Quiesce struct {
	Quiesce   []string `json:"quiesce"`
	Unquiesce []string `json:"unquiesce"`
	// FailurePattern, when it matches a quiesce command's output
	// (matched case-insensitively), fails the step even though the
	// command returned.
	FailurePattern string `json:"failurePattern,omitempty"`
	// Replies names the reply that confirms each command. A backup pauses
	// saving only when every command has one.
	Replies []QuiesceReply `json:"replies,omitempty"`
}

// QuiesceReply is the reply that confirms one quiesce or unquiesce command.
// Pattern must match the whole trimmed reply.
type QuiesceReply struct {
	Command string `json:"command"`
	Pattern string `json:"pattern"`
}

// Parse decodes the GAMEPLANE_CAPABILITIES env value. Empty input means
// no declared capabilities (nil, nil).
func Parse(raw string) (*Spec, error) {
	if raw == "" {
		return nil, nil
	}
	var s Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, fmt.Errorf("parse capabilities: %w", err)
	}
	return &s, nil
}
