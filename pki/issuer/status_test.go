package issuer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/pki"
)

func TestStatusFollowsTheTransition(t *testing.T) {
	store := newMemory(webParts)
	var seen Legacy
	var failure error
	i, _ := newIssuer(t, store, func(c *Config) {
		c.Legacy = func(context.Context) (*Legacy, error) {
			copied := seen
			return &copied, failure
		}
	})
	want := func(phase, authorities, dependents, total string) {
		t.Helper()
		got := store.published[Status]
		if got["phase"] != phase || got["legacyAuthorities"] != authorities ||
			got["legacyDependents"] != dependents || got["legacyDependentsTotal"] != total {
			t.Fatalf("status %v, want %s, %q, %q, %s", got, phase, authorities, dependents, total)
		}
	}

	pass(t, i)
	want(PhaseInstallOnly, "", "", "0")

	seen = Legacy{Authorities: []string{"old"}, Dependents: []Dependent{
		{Namespace: "games", Server: "b", Role: pki.RoleAgent}, {Namespace: "games", Server: "a", Role: pki.RoleAgent},
	}}
	pass(t, i)
	want(PhaseTransition, "old", "games/a/agent\ngames/b/agent", "2")
	if snapshot := i.Snapshot(); snapshot.Legacy == nil || len(snapshot.Legacy.Dependents) != 2 {
		t.Fatalf("snapshot %+v", snapshot)
	}

	// A state that cannot be read is never reported as finished.
	failure = errors.New("no answer")
	if err := i.Pass(t.Context()); !errors.Is(err, failure) {
		t.Fatalf("err = %v", err)
	}
	want(PhaseUnknown, "", "", "")
	if i.Snapshot().Legacy != nil {
		t.Fatal("the snapshot claims to know what is left")
	}
}

func TestTheInstallCAIsNoOldAuthority(t *testing.T) {
	store := newMemory(webParts)
	var authorities []string
	i, _ := newIssuer(t, store, func(c *Config) {
		c.Legacy = func(context.Context) (*Legacy, error) { return &Legacy{Authorities: authorities}, nil }
	})
	pass(t, i)
	authorities = []string{i.Snapshot().CAFingerprint}
	pass(t, i)
	if phase := store.published[Status]["phase"]; phase != PhaseInstallOnly {
		t.Fatalf("phase %s", phase)
	}
}

func TestStatusListsAtMost200Dependents(t *testing.T) {
	legacy := &Legacy{}
	for n := range maxDependents + 5 {
		legacy.Dependents = append(legacy.Dependents, Dependent{Namespace: "games", Server: fmt.Sprintf("s%03d", n), Role: pki.RoleAgent})
	}
	status := legacy.status()
	if n := len(strings.Split(status["legacyDependents"], "\n")); n != maxDependents || status["legacyDependentsTotal"] != "205" {
		t.Fatalf("%d listed, total %s", n, status["legacyDependentsTotal"])
	}
}
