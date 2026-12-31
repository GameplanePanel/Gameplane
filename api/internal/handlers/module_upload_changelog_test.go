package handlers

import (
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/modulenotes"
)

func TestParseUploadedBundle_Changelog(t *testing.T) {
	t.Parallel()
	const good = "apiVersion: gameplane.local/module-changelog/v1\nreleases:\n  - version: 2.0.0\n    notes: New belts.\n"
	files := validBundleFiles()
	files["factorio/"+modulenotes.FileName] = good
	got, _, err := parseUploadedBundle(bundleTarGz(t, files))
	if err != nil {
		t.Fatal(err)
	}
	if string(got[modulenotes.FileName]) != good {
		t.Errorf("stored notes: %q", got[modulenotes.FileName])
	}

	for name, text := range map[string]string{
		"not YAML":                 "releases: [",
		"a note above the version": strings.Replace(good, "2.0.0", "2.1.0", 1),
		"unknown field":            good + "    urgent: true\n",
		"empty":                    "",
	} {
		files["factorio/"+modulenotes.FileName] = text
		if _, _, err := parseUploadedBundle(bundleTarGz(t, files)); err == nil || !strings.Contains(err.Error(), modulenotes.FileName) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}
