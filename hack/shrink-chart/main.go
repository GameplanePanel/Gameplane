// Command shrink-chart makes packaged Helm charts smaller without changing what
// they render. It rewrites each given .tgz in place:
//
//   - The text of template comments ({{/* ... */}}) is removed. The comments
//     explain the chart to its developers and stay in Git. The line breaks
//     stay, so a template error still names the line of the source file.
//   - The archive is compressed with the strongest gzip level; `helm package`
//     uses the default one.
//
// Every changed template is parsed before and after with Go's template parser,
// the one Helm uses. Unless both parse to the same tree, which means the same
// output for every possible value, the command fails and leaves the package as
// it was. No other file in the package changes: values.yaml keeps its comments,
// and so do the YAML comments of the templates.
//
// The release, the size check and the add-on installer image all use it (spec
// 058, specs/058-split-helm-chart/contracts/size-budget.md).
//
// Usage: GOWORK=off go run ./hack/shrink-chart/main.go CHART.tgz...
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template/parse"
)

// comment matches a template comment with its delimiters and trim markers.
var comment = regexp.MustCompile(`(?s)(\{\{(?:-\s+)?/\*)(.*?)(\*/(?:\s+-)?\}\})`)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: shrink-chart CHART.tgz...")
		os.Exit(2)
	}
	for _, path := range os.Args[1:] {
		if err := shrinkFile(path); err != nil {
			fmt.Fprintf(os.Stderr, "shrink-chart: %s: %v\n", path, err)
			os.Exit(1)
		}
	}
}

func shrinkFile(path string) error {
	before, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	after, err := shrink(before)
	if err != nil {
		return err
	}
	// Written next to the package and renamed, so a failure never leaves half a file.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, after, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	fmt.Printf("shrink-chart: %s: %d to %d bytes\n", filepath.Base(path), len(before), len(after))
	return nil
}

// shrink returns the package with its template comments emptied.
func shrink(pkg []byte) ([]byte, error) {
	in, err := gzip.NewReader(bytes.NewReader(pkg))
	if err != nil {
		return nil, fmt.Errorf("read gzip: %w", err)
	}
	var out bytes.Buffer
	zip, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
	if err != nil {
		return nil, fmt.Errorf("write gzip: %w", err)
	}
	// Helm marks its packages in the gzip header.
	zip.Header = in.Header

	files, archive := tar.NewReader(in), tar.NewWriter(zip)
	for {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar: %w", err)
		}
		content, err := io.ReadAll(files)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", header.Name, err)
		}
		if isTemplate(header.Name) {
			if content, err = stripComments(header.Name, content); err != nil {
				return nil, err
			}
			header.Size = int64(len(content))
		}
		if err := archive.WriteHeader(header); err != nil {
			return nil, fmt.Errorf("write %s: %w", header.Name, err)
		}
		if _, err := archive.Write(content); err != nil {
			return nil, fmt.Errorf("write %s: %w", header.Name, err)
		}
	}
	if err := archive.Close(); err != nil {
		return nil, fmt.Errorf("write tar: %w", err)
	}
	if err := zip.Close(); err != nil {
		return nil, fmt.Errorf("write gzip: %w", err)
	}
	return out.Bytes(), nil
}

// isTemplate reports whether Helm renders the file: <chart>/templates/... of
// the chart itself or of a chart vendored below <chart>/charts/.
func isTemplate(name string) bool {
	parts := strings.Split(name, "/")
	for len(parts) > 3 && parts[1] == "charts" {
		parts = parts[2:]
	}
	return len(parts) > 2 && parts[1] == "templates"
}

// stripComments empties the template comments of one file and proves that the
// template stays the same.
func stripComments(name string, source []byte) ([]byte, error) {
	stripped := comment.ReplaceAllFunc(source, func(match []byte) []byte {
		part := comment.FindSubmatch(match)
		lines := bytes.Repeat([]byte("\n"), bytes.Count(part[2], []byte("\n")))
		return bytes.Join([][]byte{part[1], lines, part[3]}, nil)
	})
	if bytes.Equal(stripped, source) {
		return source, nil
	}
	want, err := parseTemplate(name, source)
	if err != nil {
		return nil, err
	}
	got, err := parseTemplate(name, stripped)
	if err != nil {
		return nil, fmt.Errorf("without its comments: %w", err)
	}
	if len(got) != len(want) {
		return nil, fmt.Errorf("%s: removing the comments changes the template", name)
	}
	for tree, body := range want {
		if other, ok := got[tree]; !ok || other != body {
			return nil, fmt.Errorf("%s: removing the comments changes the template %q", name, tree)
		}
	}
	return stripped, nil
}

// parseTemplate returns the parsed form of the file and of each template it
// defines. Comments are not part of it.
func parseTemplate(name string, source []byte) (map[string]string, error) {
	tree := parse.New(name)
	// Helm's own functions are unknown here, and do not matter for the comparison.
	tree.Mode = parse.SkipFuncCheck
	trees := map[string]*parse.Tree{}
	if _, err := tree.Parse(string(source), "", "", trees); err != nil {
		return nil, fmt.Errorf("parse template: %w", err)
	}
	parsed := make(map[string]string, len(trees))
	for key, value := range trees {
		parsed[key] = value.Root.String()
	}
	return parsed, nil
}
