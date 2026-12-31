package handlers

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// A form waits at most five seconds for a list before it falls back to typing.
const (
	clusterChoiceTimeout = 4 * time.Second
	clusterChoiceLimit   = 1000
	clusterChoicePage    = 100
)

// clusterChoices answers a dropdown filled from a cluster. Available is false
// when the list could not be read: the form then lets the user type the name.
type clusterChoices struct {
	Available bool            `json:"available"`
	Partial   bool            `json:"partial"`
	Items     []clusterChoice `json:"items"`
}

// clusterChoice is one name a field accepts. Keys are the key names of a
// Secret, never its values.
type clusterChoice struct {
	Name string   `json:"name"`
	Hint string   `json:"hint,omitempty"`
	Keys []string `json:"keys,omitempty"`
}

// listedChoices sorts the names, merges the hints of repeated ones and caps
// the list.
func listedChoices(items []clusterChoice, partial bool) clusterChoices {
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b clusterChoice) int { return strings.Compare(a.Name, b.Name) })
	out := make([]clusterChoice, 0, len(sorted))
	for _, item := range sorted {
		if last := len(out) - 1; last >= 0 && out[last].Name == item.Name {
			out[last].Hint = joinHints(out[last].Hint, item.Hint)
			continue
		}
		if len(out) == clusterChoiceLimit {
			partial = true
			break
		}
		out = append(out, item)
	}
	return clusterChoices{Available: true, Partial: partial, Items: out}
}

func joinHints(hints ...string) string {
	return strings.Join(slices.DeleteFunc(hints, func(hint string) bool { return hint == "" }), ", ")
}

// unavailableChoices logs why a list is missing. A Kubernetes error text can
// name objects, so only its reason is recorded.
func unavailableChoices(ctx context.Context, list string, err error) clusterChoices {
	reason := string(apierrors.ReasonForError(err))
	switch {
	case reason != "":
	case ctx.Err() != nil:
		reason = "Timeout"
	default:
		reason = "Unreadable"
	}
	slog.WarnContext(ctx, "cluster choices unavailable", "list", list, "reason", reason)
	return clusterChoices{Items: []clusterChoice{}}
}
