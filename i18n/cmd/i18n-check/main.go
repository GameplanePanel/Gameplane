// Command i18n-check validates Gameplane's language packs.
//
// App mode (default) checks the reference pack and every translation under
// <locales-dir>. It can sync the reference's server.* and notify.* entries from a
// registry, check server.* and notify.* and extracted messages for drift, report unused ids, stamp
// source hashes, and write the language manifest and a markdown summary.
//
// Module mode (--module <template.yaml>) derives the reference from the
// template and the module.yaml beside it (package modlocale, the same ids as
// gp-module i18n extract and the operator), requires <locales-dir>/en.json to
// equal the derived set, and validates every other <tag>.json against it. File
// names must be valid language tags. Without a module.yaml the module.* ids are
// not derived, so an en.json that contains them reports unknown-id.
//
// Exit status: 0 when no error-severity finding was reported, 1 when one was,
// 2 for usage errors or unreadable required files.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/GameplanePanel/gameplane/i18n/pack"
)

const (
	exitOK      = 0
	exitFinding = 1
	exitUsage   = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// options is the parsed command line.
type options struct {
	reference   string
	base        string
	extracted   string
	registry    string
	syncServer  bool
	checkServer bool
	usedIDs     string
	manifest    string
	stamp       bool
	module      string
	summary     string
	validOut    string
	dir         string
}

func run(args []string, stdout, stderr io.Writer) int {
	fset := flag.NewFlagSet("i18n-check", flag.ContinueOnError)
	fset.SetOutput(stderr)
	var o options
	fset.StringVar(&o.reference, "reference", "en", "reference language tag")
	fset.StringVar(&o.base, "base", "", "previous language packs directory, for the summary's old completeness")
	fset.StringVar(&o.extracted, "extracted", "", "formatjs-extracted messages file to compare with the reference")
	fset.StringVar(&o.registry, "registry", "", "JSON registry of server.* and notify.* messages (required by --sync-server and --check-server)")
	fset.BoolVar(&o.syncServer, "sync-server", false, "replace the reference's server.* and notify.* entries with the registry")
	fset.BoolVar(&o.checkServer, "check-server", false, "report server.* and notify.* entries that differ from the registry")
	fset.StringVar(&o.usedIDs, "used-ids", "", "file listing the message ids code uses, one per line")
	fset.StringVar(&o.manifest, "manifest", "", "write the language manifest JSON to this file")
	fset.BoolVar(&o.stamp, "stamp", false, "record sourceHash in <tag>/.review.json for translated entries that lack one")
	fset.StringVar(&o.module, "module", "", "module mode: check flat <tag>.json packs against this template")
	fset.StringVar(&o.summary, "summary", "", "append a markdown summary to this file")
	fset.StringVar(&o.validOut, "valid-out", "", "write each pack's usable entries (the ones the dashboard shows) to <dir>/<tag>/app.json")

	if err := fset.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fset.NArg() != 1 {
		say(stderr, "i18n-check: exactly one <locales-dir> argument is required\n")
		fset.Usage()
		return exitUsage
	}
	o.dir = fset.Arg(0)
	if err := o.checkUsage(); err != nil {
		return fail(stderr, err)
	}
	if o.module != "" {
		return runModule(o, stdout, stderr)
	}
	return runApp(o, stdout, stderr)
}

// checkUsage rejects flag combinations that cannot work together.
func (o options) checkUsage() error {
	if (o.syncServer || o.checkServer) && o.registry == "" {
		return errors.New("--sync-server and --check-server need --registry")
	}
	if o.module == "" {
		return nil
	}
	appOnly := []struct {
		name string
		set  bool
	}{
		{"--manifest", o.manifest != ""},
		{"--stamp", o.stamp},
		{"--sync-server", o.syncServer},
		{"--check-server", o.checkServer},
		{"--registry", o.registry != ""},
		{"--extracted", o.extracted != ""},
		{"--used-ids", o.usedIDs != ""},
		{"--base", o.base != ""},
		{"--valid-out", o.validOut != ""},
	}
	for _, f := range appOnly {
		if f.set {
			return fmt.Errorf("%s is not valid with --module", f.name)
		}
	}
	return nil
}

func runApp(o options, stdout, stderr io.Writer) int {
	refDir := filepath.Join(o.dir, o.reference)
	refFile := o.reference + "/app.json"
	refPath := filepath.Join(refDir, "app.json")
	refData, err := os.ReadFile(filepath.Clean(refPath))
	if err != nil {
		return fail(stderr, fmt.Errorf("read reference: %w", err))
	}

	var registry map[string]pack.Entry
	if o.syncServer || o.checkServer {
		if registry, err = loadRegistry(o.registry); err != nil {
			return fail(stderr, err)
		}
	}
	var extracted []byte
	if o.extracted != "" {
		if extracted, err = os.ReadFile(filepath.Clean(o.extracted)); err != nil {
			return fail(stderr, fmt.Errorf("read extracted messages: %w", err))
		}
	}
	var used map[string]struct{}
	if o.usedIDs != "" {
		if used, err = readIDs(o.usedIDs); err != nil {
			return fail(stderr, err)
		}
	}

	ref, err := pack.ParseEntries(refData)
	if err != nil {
		return report(stdout, []pack.Finding{errFinding(pack.CodeMalformedPack, refFile, pack.IDPack, err.Error())})
	}
	if o.syncServer {
		if err := syncServer(refPath, ref, registry); err != nil {
			return fail(stderr, err)
		}
		return exitOK
	}

	findings := pack.ValidateReference(ref, refFile)
	refMeta, _, metaFindings, err := readMeta(filepath.Join(refDir, "meta.json"), o.reference, o.reference+"/meta.json", false)
	if err != nil {
		return fail(stderr, err)
	}
	findings = append(findings, metaFindings...)
	if o.checkServer {
		findings = append(findings, checkServer(ref, registry, refFile)...)
	}
	if o.extracted != "" {
		findings = append(findings, checkExtracted(ref, extracted, refFile)...)
	}
	if o.usedIDs != "" {
		findings = append(findings, checkUsed(ref, used, refFile)...)
	}

	trs, trFindings, err := loadTranslations(o.dir, o.reference, ref)
	if err != nil {
		return fail(stderr, err)
	}
	findings = append(findings, trFindings...)
	if o.stamp {
		if err := stampTranslations(ref, trs); err != nil {
			return fail(stderr, err)
		}
	}

	if o.validOut != "" {
		if err := writeValidPacks(o.validOut, o.reference, ref, trs); err != nil {
			return fail(stderr, err)
		}
	}
	rows := manifestRows(o.reference, refMeta, ref, trs)
	if o.manifest != "" {
		if err := writeManifest(o.manifest, rows); err != nil {
			return fail(stderr, err)
		}
	}
	pack.SortFindings(findings)
	if o.summary != "" {
		if err := writeSummary(o.summary, findings, summaryRows(o, rows)); err != nil {
			return fail(stderr, err)
		}
	}
	return report(stdout, findings)
}

// translation is one non-reference app pack under the locales directory.
type translation struct {
	tag       string
	dir       string
	entries   map[string]pack.Entry
	meta      pack.Meta
	metaOK    bool
	inline    bool // app.json still carries sourceHash keys
	reviewBad bool // .review.json did not parse; --stamp leaves this pack alone
}

// loadTranslations validates every other directory that has an app.json.
// Directories without one are skipped. Packs that fail to parse are reported
// and left out of the returned list.
func loadTranslations(dir, reference string, ref map[string]pack.Entry) ([]translation, []pack.Finding, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("read locales: %w", err)
	}
	var (
		out      []translation
		findings []pack.Finding
	)
	for _, d := range dirEntries {
		if !d.IsDir() || d.Name() == reference {
			continue
		}
		tag := d.Name()
		packDir := filepath.Join(dir, tag)
		file := tag + "/app.json"
		data, err := os.ReadFile(filepath.Clean(filepath.Join(packDir, "app.json")))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", file, err)
		}
		meta, metaOK, metaFindings, err := readMeta(filepath.Join(packDir, "meta.json"), tag, tag+"/meta.json", true)
		if err != nil {
			return nil, nil, err
		}
		findings = append(findings, metaFindings...)
		entries, err := pack.ParseEntries(data)
		if err != nil {
			findings = append(findings, errFinding(pack.CodeMalformedPack, file, pack.IDPack, err.Error()))
			continue
		}
		inline := pack.HasInlineHashes(entries)
		hashes, reviewFindings, err := loadReview(packDir, tag)
		if err != nil {
			return nil, nil, err
		}
		findings = append(findings, reviewFindings...)
		if hashes != nil {
			entries = pack.ApplyReview(entries, hashes)
		}
		findings = append(findings, pack.ValidateTranslation(ref, entries, file)...)
		out = append(out, translation{tag: tag, dir: packDir, entries: entries, meta: meta, metaOK: metaOK, inline: inline, reviewBad: len(reviewFindings) > 0})
	}
	return out, findings, nil
}

// readMeta reads and validates a pack's meta.json. A missing file is a finding
// when required is set and otherwise means the pack has no metadata. Only an
// unreadable file is returned as an error; ok reports whether the metadata is
// usable.
func readMeta(path, tag, file string, required bool) (meta pack.Meta, ok bool, findings []pack.Finding, err error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		if required {
			return pack.Meta{}, false, []pack.Finding{errFinding(pack.CodeInvalidMeta, file, pack.IDMeta, "meta.json is missing")}, nil
		}
		return pack.Meta{}, false, nil, nil
	}
	if err != nil {
		return pack.Meta{}, false, nil, fmt.Errorf("read %s: %w", file, err)
	}
	findings = pack.ValidateMeta(data, tag, file)
	meta, parseErr := pack.ParseMeta(data)
	return meta, parseErr == nil && !hasErrors(findings), findings, nil
}

// loadReview reads a pack's review file. A missing file means there are no
// recorded hashes (nil, no findings). A file that does not parse is reported as
// a finding and ignored, so the pack is still validated. Only an unreadable
// file is returned as an error.
func loadReview(packDir, tag string) (map[string]string, []pack.Finding, error) {
	file := tag + "/" + pack.ReviewFile
	data, err := os.ReadFile(filepath.Clean(filepath.Join(packDir, pack.ReviewFile)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read %s/%s: %w", tag, pack.ReviewFile, err)
	}
	hashes, err := pack.ParseReview(data)
	if err != nil {
		return nil, []pack.Finding{errFinding(pack.CodeMalformedPack, file, pack.IDPack, err.Error())}, nil
	}
	return hashes, nil, nil
}

// stampTranslations records the English source hash of every translated entry
// that lacks one in <tag>/.review.json, and moves any inline sourceHash there
// from app.json. It rewrites only the files it changed. A pack whose review
// file does not parse is left alone, so its recorded hashes can be recovered.
// The review file is written before app.json loses its inline hashes, so a
// failed write never drops a hash.
func stampTranslations(ref map[string]pack.Entry, trs []translation) error {
	for i := range trs {
		tr := &trs[i]
		if tr.reviewBad {
			continue
		}
		stamped, changed := pack.Stamp(ref, tr.entries)
		if !changed && !tr.inline {
			continue
		}
		tr.entries = stamped
		stripped, hashes := pack.SplitReview(stamped)
		data, err := pack.MarshalReview(hashes)
		if err != nil {
			return fmt.Errorf("stamp %s: %w", tr.tag, err)
		}
		if err := writeInDir(tr.dir, pack.ReviewFile, data); err != nil {
			return fmt.Errorf("write stamped %s/%s: %w", tr.tag, pack.ReviewFile, err)
		}
		if tr.inline {
			// Move the hashes out of app.json, which Weblate rewrites.
			data, err := pack.Marshal(stripped)
			if err != nil {
				return fmt.Errorf("stamp %s: %w", tr.tag, err)
			}
			if err := writeInDir(tr.dir, "app.json", data); err != nil {
				return fmt.Errorf("write stamped %s/app.json: %w", tr.tag, err)
			}
			tr.inline = false
		}
	}
	return nil
}

// writeInDir writes name inside dir through an os.Root, so the write cannot
// escape dir whatever the directory listing or flags contained.
func writeInDir(dir, name string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile(name, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

// writeValidPacks writes the pack the dashboard may show for every language to
// <dir>/<tag>/app.json. The reference pack is written whole. Other packs keep
// only the entries pack.Valid accepts, so invalid, unknown and missing ids are
// left out and the dashboard falls back to English for them.
func writeValidPacks(dir, reference string, ref map[string]pack.Entry, trs []translation) error {
	packs := map[string]map[string]pack.Entry{reference: ref}
	for _, tr := range trs {
		packs[tr.tag] = pack.Valid(ref, tr.entries)
	}
	for _, tag := range slices.Sorted(maps.Keys(packs)) {
		data, err := pack.Marshal(packs[tag])
		if err != nil {
			return fmt.Errorf("valid pack %s: %w", tag, err)
		}
		packDir := filepath.Join(dir, tag)
		if err := os.MkdirAll(packDir, 0o750); err != nil {
			return fmt.Errorf("create %s: %w", packDir, err)
		}
		if err := writeInDir(packDir, "app.json", data); err != nil {
			return fmt.Errorf("write valid %s/app.json: %w", tag, err)
		}
	}
	return nil
}
