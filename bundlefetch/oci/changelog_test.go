package oci

import (
	"bytes"
	"context"
	"testing"
)

func TestPull_ReadsChangelog(t *testing.T) {
	reg := newFakeRegistry(t)
	repo := "gameplane/notes"
	want := bytes.Repeat([]byte("a"), MaxChangelogLayerSize)
	reg.pushBundle(repo, "1.0.0", map[string][]byte{
		LayerNameTemplate:  []byte("apiVersion: x"),
		LayerNameChangelog: want,
	})
	_, files, err := New(nil, true).Pull(context.Background(), reg.host()+"/"+repo, "1.0.0")
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !bytes.Equal(files[LayerNameChangelog], want) {
		t.Errorf("changelog = %d bytes, want %d", len(files[LayerNameChangelog]), len(want))
	}
}

// Release notes are an extra: too large a file must not stop an install.
func TestPull_OversizedChangelogKeepsTheBundle(t *testing.T) {
	reg := newFakeRegistry(t)
	repo := "gameplane/bignotes"
	reg.pushBundle(repo, "1.0.0", map[string][]byte{
		LayerNameTemplate:  []byte("apiVersion: x"),
		LayerNameChangelog: bytes.Repeat([]byte("a"), MaxChangelogLayerSize+1),
	})
	_, files, err := New(nil, true).Pull(context.Background(), reg.host()+"/"+repo, "1.0.0")
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if !bytes.Equal(files[LayerNameChangelog], OversizedChangelog) {
		t.Errorf("changelog = %.40q, want the oversized marker", files[LayerNameChangelog])
	}
	if string(files[LayerNameTemplate]) != "apiVersion: x" {
		t.Error("the template was not read")
	}
}
