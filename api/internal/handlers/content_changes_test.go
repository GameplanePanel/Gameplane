package handlers

import (
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestBulkModIDEffectsAndBackupDestination(t *testing.T) {
	before := []ModID{{ID: "a"}, {ID: "b"}, {ID: "old"}}
	for _, tc := range []struct {
		after   []ModID
		actions []string
		valid   bool
	}{
		{before, nil, true},
		{[]ModID{{ID: "b"}, {ID: "a", Name: "new label"}, {ID: "new"}}, []string{"content.install", "content.update", "content.remove"}, true},
		{nil, []string{"content.remove"}, true},
		{[]ModID{{ID: "a"}, {ID: "a"}}, nil, false},
	} {
		got, ok := changedModIDs(before, tc.after)
		if ok != tc.valid || !slices.Equal(got, tc.actions) {
			t.Fatalf("%v = %v,%t", tc.after, got, ok)
		}
	}
	server := &unstructured.Unstructured{Object: map[string]any{}}
	server.SetAnnotations(map[string]string{"unrelated": "keep"})
	(packDestination{name: "store", uid: "secret-1"}).stamp(server)
	if a := server.GetAnnotations(); a[packDestinationName] != "store" || a[packDestinationUID] != "secret-1" {
		t.Fatalf("missing destination identity: %v", a)
	}
	(packDestination{}).stamp(server)
	if a := server.GetAnnotations(); len(a) != 1 || a["unrelated"] != "keep" {
		t.Fatalf("stale destination identity: %v", a)
	}
}
