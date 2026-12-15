package scope

import (
	"errors"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestConfiguredNamespacesPreserveFirstOccurrence(t *testing.T) {
	for _, tc := range []struct {
		extra string
		want  []string
	}{
		{"", []string{DefaultNamespace}},
		{",gameplane-games,, , gameplane-games ", []string{DefaultNamespace}},
		{" blue,blue , gameplane-games, green,blue, green ,red,red,,,", []string{DefaultNamespace, "blue", "green", "red"}},
	} {
		if got := configuredNamespaces(tc.extra); !slices.Equal(got, tc.want) {
			t.Errorf("extra namespaces %q yielded %q, want %q", tc.extra, got, tc.want)
		}
	}
}

func TestResolve(t *testing.T) {
	saved := AllowedNamespaces
	t.Cleanup(func() { AllowedNamespaces = saved })
	AllowedNamespaces = []string{DefaultNamespace, "extra"}

	t.Run("missing param returns default", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		got, err := Resolve(req)
		if err != nil || got != DefaultNamespace {
			t.Fatalf("got %q err=%v", got, err)
		}
	})

	t.Run("default explicitly allowed", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/?namespace="+DefaultNamespace, nil)
		got, err := Resolve(req)
		if err != nil || got != DefaultNamespace {
			t.Fatalf("got %q err=%v", got, err)
		}
	})

	t.Run("allow-listed extra namespace resolves", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/?namespace=extra", nil)
		got, err := Resolve(req)
		if err != nil || got != "extra" {
			t.Fatalf("got %q err=%v", got, err)
		}
	})

	t.Run("unknown namespace forbidden", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/?namespace=other", nil)
		_, err := Resolve(req)
		if !errors.Is(err, ErrForbiddenNamespace) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestContains(t *testing.T) {
	if contains(nil, "x") {
		t.Fatal("empty slice should not contain anything")
	}
	if !contains([]string{"a", "b", "c"}, "b") {
		t.Fatal("expected hit")
	}
	if contains([]string{"a", "b"}, "z") {
		t.Fatal("expected miss")
	}
}
