package modsrc

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/bundlefetch/oci"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const testNotes = "apiVersion: gameplane.local/module-changelog/v1\nreleases:\n  - {version: 1.0.0, notes: First version.}\n"

// changelogFetchers returns one Fetcher per way that a source delivers a bundle.
// notes is nil for a module without a changelog.yaml.
func changelogFetchers(t *testing.T, notes *string) map[string]Fetcher {
	t.Helper()
	files := validModuleFiles("mc", "1.0.0")
	if notes != nil {
		files[FileChangelog] = *notes
	}
	raw := map[string][]byte{}
	for name, body := range files {
		raw[name] = []byte(body)
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "mc/" + name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	archive, err := extractArchive(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}

	dir := moduleDirFS(map[string]map[string]string{"mc": files})
	return map[string]Fetcher{
		"oci": NewOCI(&fakeOCIClient{
			tags:  map[string][]string{"r/mc": {"1.0.0"}},
			files: map[string]map[string][]byte{"r/mc:1.0.0": raw},
		}, "r", []string{"mc"}),
		"git":    newFSFetcher(staticFS(dir, "git:abc"), "git:repo", nil),
		"local":  newFSFetcher(staticFS(dir, ""), "local:x", nil),
		"http":   newFSFetcher(staticFS(archive, ""), "https://example.test/m.tgz", nil),
		"upload": newUpload(uploadClient(uploadCM("bundle-mc", files)), "gameplane-system", nil),
	}
}

func TestEverySourceCarriesChangelog(t *testing.T) {
	t.Parallel()
	text, empty, big := testNotes, "", strings.Repeat("x", oci.MaxChangelogLayerSize+1)
	cases := map[string]struct {
		notes *string
		want  []byte
	}{
		"notes":     {&text, []byte(text)},
		"none":      {nil, nil},
		"empty":     {&empty, []byte{}},
		"oversized": {&big, oci.OversizedChangelog},
	}
	for name, tc := range cases {
		for source, f := range changelogFetchers(t, tc.notes) {
			t.Run(name+"/"+source, func(t *testing.T) {
				b, err := f.Pull(context.Background(), "mc", "1.0.0")
				if err != nil {
					t.Fatal(err)
				}
				entries, logs, _, err := Index(context.Background(), f)
				if err != nil || len(entries) != 1 {
					t.Fatalf("entries = %v, error = %v", entries, err)
				}
				indexed, known := logs["mc"]
				if !known {
					t.Fatal("the index does not say whether the module has notes")
				}
				for _, got := range [][]byte{b.Changelog, indexed} {
					if !bytes.Equal(got, tc.want) || (got == nil) != (tc.want == nil) {
						t.Errorf("changelog = %.40q (nil %v), want %.40q", got, got == nil, tc.want)
					}
				}
			})
		}
	}
}

type indexOnly struct{ Fetcher }

func (indexOnly) Index(context.Context) ([]gameplanev1alpha1.ModuleEntry, []string, error) {
	return []gameplanev1alpha1.ModuleEntry{{Name: "mc"}}, []string{"w"}, nil
}

func TestIndexWithoutChangelogs(t *testing.T) {
	t.Parallel()
	entries, logs, warnings, err := Index(context.Background(), indexOnly{})
	if err != nil || logs != nil || len(entries) != 1 || len(warnings) != 1 {
		t.Fatalf("Index = %v, %v, %v, %v", entries, logs, warnings, err)
	}
}
