package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"strings"
	"testing"
)

type file struct{ name, content string }

func pack(t *testing.T, files []file) []byte {
	t.Helper()
	var out bytes.Buffer
	zip := gzip.NewWriter(&out)
	archive := tar.NewWriter(zip)
	for _, f := range files {
		if err := archive.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(archive, f.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(archive.Close(), zip.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func unpack(t *testing.T, pkg []byte) []file {
	t.Helper()
	zip, err := gzip.NewReader(bytes.NewReader(pkg))
	if err != nil {
		t.Fatal(err)
	}
	var files []file
	archive := tar.NewReader(zip)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(archive)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file{header.Name, string(content)})
	}
}

func TestShrink(t *testing.T) {
	const values = "# A setting.\nport: 1 # {{/* not a template */}}\n"
	in := []file{
		{"demo/Chart.yaml", "name: demo\n"},
		{"demo/values.yaml", values},
		{"demo/files/run.sh", "{{/* read with .Files, not rendered */}}\n"},
		{"demo/templates/_a.tpl", "{{/*\nWhy.\n\nMore.\n*/}}\n{{- define \"a\" }}{{- /* x */ -}} a {{ end }}"},
		{"demo/templates/b.yaml", "# kept\nx: {{ include \"a\" . | quote }}{{- /*\n  y */}}\n"},
		{"demo/charts/lib/templates/_c.tpl", "{{/* lib */ -}}\n{{ define \"c\" }}c{{ end }}"},
	}
	want := []file{
		in[0], in[1], in[2],
		{"demo/templates/_a.tpl", "{{/*\n\n\n\n*/}}\n{{- define \"a\" }}{{- /**/ -}} a {{ end }}"},
		{"demo/templates/b.yaml", "# kept\nx: {{ include \"a\" . | quote }}{{- /*\n*/}}\n"},
		{"demo/charts/lib/templates/_c.tpl", "{{/**/ -}}\n{{ define \"c\" }}c{{ end }}"},
	}
	out, err := shrink(pack(t, in))
	if err != nil {
		t.Fatal(err)
	}
	got := unpack(t, out)
	if len(got) != len(want) {
		t.Fatalf("got %d files, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("file %d:\n got %q\nwant %q", i, got[i], want[i])
		}
	}
}

func TestShrinkRefusesAChangedTemplate(t *testing.T) {
	// Not a comment: text inside a string, which the output would lose.
	const source = "x: {{ print `{{/* shown to the user */}}` }}\n"
	_, err := shrink(pack(t, []file{{"demo/templates/a.yaml", source}}))
	if err == nil || !strings.Contains(err.Error(), "changes the template") {
		t.Fatalf("got error %v, want a refusal", err)
	}
}

func TestShrinkRefusesABrokenTemplate(t *testing.T) {
	_, err := shrink(pack(t, []file{{"demo/templates/a.yaml", "{{/* x */}}{{ if }}"}}))
	if err == nil || !strings.Contains(err.Error(), "parse template") {
		t.Fatalf("got error %v, want a parse error", err)
	}
}
