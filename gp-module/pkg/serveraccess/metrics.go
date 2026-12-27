package serveraccess

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
)

// ScopedStatus is the private GET route below a UID-guarded agent target.
const ScopedStatus = "/scoped/status/v1"

// MaxStatusMetrics matches the GameTemplate schema.
const MaxStatusMetrics = 16

// The status agent bounds the size of each command and extraction rule.
const (
	MaxStatusCommandBytes = 1024
	MaxStatusRegexBytes   = 4096
)

// StatusMetric is the exact readout declaration delivered to a game agent.
type StatusMetric struct {
	ID          string             `json:"id"`
	DisplayName string             `json:"displayName,omitempty"`
	Command     string             `json:"command"`
	Regex       string             `json:"regex"`
	Unit        string             `json:"unit,omitempty"`
	Performance *PerformanceMetric `json:"performance,omitempty"`
}

// PerformanceMetric opts a readout into independent numeric monitoring.
type PerformanceMetric struct {
	Signal            string  `json:"signal"`
	Unit              string  `json:"unit"`
	DegradedThreshold *string `json:"degradedThreshold,omitempty"`
}

// Definition identifies the implementation loaded in the agent. The API
// separately requires the full, current selector for the admitted template.
func (m StatusMetric) Definition(game, protocol string) string {
	if game == "" || protocol == "" || protocol == "none" || !actionName.MatchString(m.ID) ||
		len(m.Command) > MaxStatusCommandBytes || len(m.Regex) > MaxStatusRegexBytes ||
		m.ValidateQuery(game, protocol) != nil {
		return ""
	}
	re, err := regexp.Compile(m.Regex)
	if err != nil {
		return ""
	}
	if i := re.SubexpIndex("value"); i < 0 || slices.Contains(re.SubexpNames()[i+1:], "value") {
		return ""
	}
	binding := struct {
		Game, Protocol string
		Metric         StatusMetric
		Requires       string `json:",omitempty"`
	}{Game: game, Protocol: protocol, Metric: m}
	if m.RequiresPlayerCount(game, protocol) {
		binding.Requires = "players.count"
	}
	data, err := json.Marshal(binding)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// MetricReading binds one value to the requested implementation. Labels
// and units come from the authorized template, never the response.
type MetricReading struct {
	ID         string `json:"id"`
	Definition string `json:"definition"`
	Value      string `json:"value"`
}
