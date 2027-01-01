package source

import (
	"context"
	"errors"
	"testing"
)

// resolvingClient is an ocisrcClient that can also look a digest up.
type resolvingClient struct {
	ocisrcClient
	err error
}

func (c *resolvingClient) Resolve(_ context.Context, ref, reference string) (string, error) {
	return ref + "@" + reference, c.err
}

func TestResolveDigest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		cli  OCIClient
		want string
	}{
		{"resolves", &resolvingClient{}, "reg/one@1.0.0"},
		{"lookup fails", &resolvingClient{err: errors.New("not found")}, ""},
		{"client cannot resolve", &ocisrcClient{}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ResolveDigest(t.Context(), tc.cli, "reg/one", "1.0.0"); got != tc.want {
				t.Fatalf("ResolveDigest = %q, want %q", got, tc.want)
			}
		})
	}
}
