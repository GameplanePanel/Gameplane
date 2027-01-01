package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/i18n/modlocale"
	"github.com/GameplanePanel/gameplane/i18n/pack"
	"gopkg.in/yaml.v3"
)

func runModule(o options, stdout, stderr io.Writer) int {
	tplData, err := os.ReadFile(filepath.Clean(o.module))
	if err != nil {
		return fail(stderr, fmt.Errorf("read template: %w", err))
	}
	derived, err := deriveModuleRefs(o.module, tplData)
	if err != nil {
		return fail(stderr, err)
	}

	refFile := o.reference + ".json"
	refData, err := os.ReadFile(filepath.Clean(filepath.Join(o.dir, refFile)))
	if err != nil {
		return fail(stderr, fmt.Errorf("read reference: %w", err))
	}
	ref, err := pack.ParseEntries(refData)
	if err != nil {
		return report(stdout, []pack.Finding{errFinding(pack.CodeMalformedPack, refFile, pack.IDPack, err.Error())})
	}
	findings := pack.ValidateReference(ref, refFile)
	// The reference must equal the ids derived from the YAML, even when that
	// set is empty; every translation is then validated against the derived set.
	findings = append(findings, checkModuleDrift(ref, derived, refFile)...)
	ref = derived

	dirEntries, err := os.ReadDir(o.dir)
	if err != nil {
		return fail(stderr, fmt.Errorf("read locales: %w", err))
	}
	// The review file maps each tag to its recorded hashes. A missing file means
	// none; one that does not parse is reported and ignored.
	var review map[string]map[string]string
	reviewData, err := os.ReadFile(filepath.Clean(filepath.Join(o.dir, pack.ReviewFile)))
	switch {
	case err == nil:
		parsed, parseErr := pack.ParseModuleReview(reviewData)
		if parseErr != nil {
			findings = append(findings, errFinding(pack.CodeMalformedPack, pack.ReviewFile, pack.IDPack, parseErr.Error()))
		} else {
			review = parsed
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fail(stderr, fmt.Errorf("read %s: %w", pack.ReviewFile, err))
	}
	for _, d := range dirEntries {
		name := d.Name()
		if d.IsDir() || name == refFile || name == pack.ReviewFile || !strings.HasSuffix(name, ".json") {
			continue
		}
		stem := strings.TrimSuffix(name, ".json")
		if !pack.ValidTag(stem) {
			findings = append(findings, errFinding(pack.CodeMalformedPack, name, pack.IDPack, fmt.Sprintf("%q is not a valid language tag", stem)))
			continue
		}
		data, err := os.ReadFile(filepath.Clean(filepath.Join(o.dir, name)))
		if err != nil {
			return fail(stderr, fmt.Errorf("read %s: %w", name, err))
		}
		tr, err := pack.ParseEntries(data)
		if err != nil {
			findings = append(findings, errFinding(pack.CodeMalformedPack, name, pack.IDPack, err.Error()))
			continue
		}
		tr = pack.ApplyReview(tr, review[stem])
		findings = append(findings, pack.ValidateTranslation(ref, tr, name)...)
	}

	pack.SortFindings(findings)
	if o.summary != "" {
		if err := writeSummary(o.summary, findings, nil); err != nil {
			return fail(stderr, err)
		}
	}
	return report(stdout, findings)
}

// deriveModuleRefs derives the reference pack from the template and the
// module.yaml that sits beside it (when there is one).
func deriveModuleRefs(templatePath string, templateData []byte) (map[string]pack.Entry, error) {
	var tmpl map[string]any
	if err := yaml.Unmarshal(templateData, &tmpl); err != nil {
		return nil, fmt.Errorf("parse template: %w", err)
	}
	var meta map[string]any
	metaData, err := os.ReadFile(filepath.Clean(filepath.Join(filepath.Dir(templatePath), "module.yaml")))
	switch {
	case err == nil:
		if err := yaml.Unmarshal(metaData, &meta); err != nil {
			return nil, fmt.Errorf("parse module.yaml: %w", err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("read module.yaml: %w", err)
	}
	return modlocale.References(modlocale.Derive(meta, tmpl)), nil
}

// checkModuleDrift compares the written reference with the ids derived from
// the template: a derived id that is missing or whose English text changed is
// extract-drift, and an id the template no longer yields is unknown-id.
func checkModuleDrift(ref, derived map[string]pack.Entry, file string) []pack.Finding {
	var out []pack.Finding
	for _, id := range slices.Sorted(maps.Keys(derived)) {
		got, ok := ref[id]
		switch {
		case !ok:
			out = append(out, errFinding(pack.CodeExtractDrift, file, id, "template references this id but the reference pack does not have it"))
		case got.DefaultMessage != derived[id].DefaultMessage:
			out = append(out, errFinding(pack.CodeExtractDrift, file, id, "reference text differs from the template"))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(ref)) {
		if _, ok := derived[id]; !ok {
			out = append(out, errFinding(pack.CodeUnknownID, file, id, "reference has an id the template does not use"))
		}
	}
	return out
}
