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

func TestTargetQueriesRejectAmbiguousOrMalformedSelectors(t *testing.T) {
	reg := fakeLister{DefaultCluster, "east"}
	for _, query := range []string{
		"cluster=local&cluster=east", "cluster=local&cl%75ster=local", "cluster=&cluster=east",
		"namespace=gameplane-games&namespac%65=extra", "namespace=&namespace=", "CLUSTER=east", "NameSpace=other",
		"cl%uster=east", "cluster=ea%st", "namespace=%ZZ", "other=1;cluster=east", "namespace=gameplane-games;other=1",
	} {
		req := httptest.NewRequestWithContext(t.Context(), "POST", "/servers?"+query, nil)
		if ValidTargetQuery(req) || RequestedCluster(req) != "" {
			t.Errorf("ambiguous target resolved %q", query)
		}
		if cl, err := ResolveCluster(req, reg); cl != "" || !errors.Is(err, ErrForbiddenCluster) {
			t.Errorf("%q cluster=%q err=%v", query, cl, err)
		}
		if ns, err := Resolve(req); ns != "" || !errors.Is(err, ErrForbiddenNamespace) {
			t.Errorf("%q namespace=%q err=%v", query, ns, err)
		}
	}
	for _, query := range []string{"", "cluster=&namespace=%20", "key=1&key=2", "cluste%72=local&namespace=gameplane-games", "name=a%3Bb%26cluster%3Deast"} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/servers?"+query, nil)
		cl, err := ResolveCluster(req, reg)
		ns, nsErr := Resolve(req)
		if !ValidTargetQuery(req) || RequestedCluster(req) != DefaultCluster || cl != DefaultCluster || err != nil || ns != DefaultNamespace || nsErr != nil {
			t.Errorf("valid query %q rejected: %q %q %v %v", query, cl, ns, err, nsErr)
		}
	}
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
