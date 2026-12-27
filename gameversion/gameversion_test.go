package gameversion

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

// minecraftPattern is the minecraft-java rule's pattern (research R4).
const minecraftPattern = `^(1\.[0-9]{1,2}(\.[0-9]{1,2})?(-(pre|rc)-?[0-9]{1,2})?|[2-9][0-9]\.[0-9]{1,2}(\.[0-9]{1,2})?(-(snapshot|pre|rc)-?[0-9]{1,2})?|(1[1-9]|2[0-5])w[0-9]{2}[a-z])$`

func minecraftRule() *Rule {
	return &Rule{
		Pattern:    minecraftPattern,
		VersionEnv: "VERSION",
		Loaders: []Loader{
			{Name: "vanilla", DisplayName: "Vanilla"},
			{Name: "forge", DisplayName: "Forge"},
			{Name: "fabric"},
		},
		Images: []ImageRange{
			{Below: "1.17", Image: "java8"},
			{Below: "1.20.5", Image: "java17"},
			{Below: "26", Image: "java21"},
			{Image: "java25"},
		},
		SnapshotImages: []ImageRange{
			{Below: "21w19", Image: "java8"},
			{Below: "24w14", Image: "java17"},
			{Image: "java21"},
		},
	}
}

func mustParse(t *testing.T, s string) Version {
	t.Helper()
	v, ok := Parse(s)
	if !ok {
		t.Fatalf("Parse(%q) failed", s)
	}
	return v
}

func TestCompareOrdering(t *testing.T) {
	t.Parallel()
	cases := []struct {
		a, b string
		want int
	}{
		{"1.7.10", "1.16.5", -1},
		{"1.16.5", "1.16.6", -1},
		{"1.16.6", "1.17", -1},
		{"1.17", "1.17.0", 0},
		{"1.21-pre1", "1.21", 0},
		{"26.1-snapshot-1", "26.1", 0},
		{"26.1-pre-2", "26.1", 0},
		{"26.1-pre2", "26.1", 0},
		{"21w18a", "21w19a", -1},
		{"21w19a", "21w19b", -1},
		{"21w19", "21w19a", -1},
		{"1.20.5", "1.20.4", 1},
		{"1.21", "21w19a", -1},
		{"21w19a", "1.21", 1},
	}
	for _, c := range cases {
		if got := Compare(mustParse(t, c.a), mustParse(t, c.b)); got != c.want {
			t.Errorf("Compare(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", "latest", "1.7.10b", "1.", ".1", "1.21-", "21w1a", "99999999999999999999.1"} {
		if _, ok := Parse(s); ok {
			t.Errorf("Parse(%q) accepted", s)
		}
	}
}

func TestMinecraftPattern(t *testing.T) {
	t.Parallel()
	re := regexp.MustCompile(minecraftPattern)
	for _, s := range []string{"1.7.10", "1.16.5", "1.21", "1.21-pre1", "1.21-rc-1", "26.1", "26.1.2", "26.1-snapshot-1", "26.1-pre-2", "24w14a", "11w49a", "25w45a"} {
		if !re.MatchString(s) {
			t.Errorf("pattern refuses %q", s)
		}
	}
	for _, s := range []string{"26w01a", "1.7.10b", "latest", "1.7.10 ", "10w01a", "1.21-beta1"} {
		if re.MatchString(s) {
			t.Errorf("pattern accepts %q", s)
		}
	}
}

func TestResolveRangeBoundaries(t *testing.T) {
	t.Parallel()
	rule := minecraftRule()
	cases := []struct {
		version, image string
		snapshot       bool
	}{
		{"1.7.10", "java8", false},
		{"1.16.5", "java8", false},
		{"1.17", "java17", false},
		{"1.17-pre1", "java17", false},
		{"1.20.4", "java17", false},
		{"1.20.5", "java21", false},
		{"1.21.11", "java21", false},
		{"26.1", "java25", false},
		{"26.1-snapshot-1", "java25", false},
		{"21w18a", "java8", true},
		{"21w19a", "java17", true},
		{"24w13a", "java17", true},
		{"24w14a", "java21", true},
		{"25w45a", "java21", true},
	}
	for _, c := range cases {
		e, err := Resolve(rule, Selection{Version: c.version, Loader: "forge"})
		if err != nil {
			t.Errorf("Resolve(%s): %v", c.version, err)
			continue
		}
		if e.Image != c.image || e.Snapshot != c.snapshot {
			t.Errorf("Resolve(%s) = image %q snapshot %v, want %q %v", c.version, e.Image, e.Snapshot, c.image, c.snapshot)
		}
	}
}

func TestResolveEntry(t *testing.T) {
	t.Parallel()
	rule := minecraftRule()
	e, err := Resolve(rule, Selection{Version: "1.7.10", Loader: "forge"})
	if err != nil {
		t.Fatal(err)
	}
	want := Entry{ID: "1.7.10+forge", Version: "1.7.10", Loader: "forge", LoaderIndex: 1, LoaderDisplayName: "Forge", Image: "java8", VersionEnv: "VERSION"}
	if e != want {
		t.Errorf("entry = %+v, want %+v", e, want)
	}
	// The loader env comes from Rules.Loaders[LoaderIndex] and is applied
	// before VersionEnv=<version>; a loader without a display name shows its name.
	e, err = Resolve(rule, Selection{Version: "1.21", Loader: "fabric"})
	if err != nil {
		t.Fatal(err)
	}
	if e.LoaderIndex != 2 || e.LoaderDisplayName != "fabric" || e.VersionEnv != "VERSION" {
		t.Errorf("fabric entry = %+v", e)
	}
}

func TestResolveErrors(t *testing.T) {
	t.Parallel()
	rule := minecraftRule()
	if _, err := Resolve(nil, Selection{Version: "1.7.10", Loader: "forge"}); !errors.Is(err, ErrNotSupported) {
		t.Errorf("nil rule: %v", err)
	}
	broken := minecraftRule()
	broken.VersionEnv = ""
	if _, err := Resolve(broken, Selection{Version: "1.7.10", Loader: "forge"}); !errors.Is(err, ErrInvalidRule) {
		t.Errorf("broken rule: %v", err)
	}
	if _, err := Resolve(rule, Selection{Version: "1.7.10b", Loader: "forge"}); !errors.Is(err, ErrPattern) {
		t.Errorf("pattern: %v", err)
	}
	if _, err := Resolve(rule, Selection{Version: "1.7.10", Loader: "spigot"}); !errors.Is(err, ErrLoader) {
		t.Errorf("loader: %v", err)
	}
	// The pattern accepts it but it is neither a release nor a snapshot.
	loose := minecraftRule()
	loose.Pattern = `^.+$`
	if _, err := Resolve(loose, Selection{Version: "latest", Loader: "forge"}); !errors.Is(err, ErrNoImage) {
		t.Errorf("unparsable: %v", err)
	}
	// No snapshot ranges: a weekly snapshot has no image.
	noSnap := minecraftRule()
	noSnap.SnapshotImages = nil
	if _, err := Resolve(noSnap, Selection{Version: "24w14a", Loader: "forge"}); !errors.Is(err, ErrNoImage) {
		t.Errorf("no snapshot ranges: %v", err)
	}
}

func TestVolumeKey(t *testing.T) {
	t.Parallel()
	a := VolumeKey(Selection{Version: "1.21-pre1", Loader: "forge"})
	b := VolumeKey(Selection{Version: "1.21", Loader: "pre1-forge"})
	if a == b {
		t.Errorf("keys collide: %q", a)
	}
	if !strings.HasPrefix(a, "1-21-pre1-forge-") || len(a) != len("1-21-pre1-forge-")+8 {
		t.Errorf("key = %q", a)
	}
	if k := VolumeKey(Selection{Version: "", Loader: ""}); len(k) != 8 {
		t.Errorf("empty selection key = %q, want 8 hex digits", k)
	}
	if k := VolumeKey(Selection{Version: "1.7.10", Loader: "Forge"}); !regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`).MatchString(k) {
		t.Errorf("key %q is not a DNS label", k)
	}
	if ID(Selection{Version: "1.7.10", Loader: "forge"}) != "1.7.10+forge" {
		t.Error("ID format")
	}
}

func TestResolveHonorsSelectionLength(t *testing.T) {
	rule := minecraftRule()
	rule.Pattern = `^1-[a-z]+$`
	sel := Selection{Version: "1-" + strings.Repeat("a", 30), Loader: "forge"}
	if _, err := Resolve(rule, sel); err != nil {
		t.Fatalf("32-character selection: %v", err)
	}
	sel.Version += "a"
	if _, err := Resolve(rule, sel); !errors.Is(err, ErrPattern) {
		t.Fatalf("overlong selection: %v", err)
	}
}

func TestCheckRule(t *testing.T) {
	t.Parallel()
	if err := CheckRule(*minecraftRule()); err != nil {
		t.Fatalf("minecraft rule: %v", err)
	}
	cases := map[string]func(r *Rule){
		"empty pattern":            func(r *Rule) { r.Pattern = "" },
		"pattern does not compile": func(r *Rule) { r.Pattern = `^(1$` },
		"pattern not anchored":     func(r *Rule) { r.Pattern = `1\.[0-9]+` },
		"pattern escaped dollar":   func(r *Rule) { r.Pattern = `^1\$` },
		"inline flag":              func(r *Rule) { r.Pattern = `^(?i)a$` },
		"named group":              func(r *Rule) { r.Pattern = `^(?P<v>a)$` },
		"posix class":              func(r *Rule) { r.Pattern = `^[[:digit:]]$` },
		"non-portable escape":      func(r *Rule) { r.Pattern = `^\pL$` },
		"no version env":           func(r *Rule) { r.VersionEnv = "" },
		"invalid version env":      func(r *Rule) { r.VersionEnv = "A=B" },
		"overlong version env":     func(r *Rule) { r.VersionEnv = strings.Repeat("A", 129) },
		"ambiguous loader":         func(r *Rule) { r.Loaders[0].Name = "forge+other" },
		"overlong loader":          func(r *Rule) { r.Loaders[0].Name = strings.Repeat("a", 41) },
		"no loaders":               func(r *Rule) { r.Loaders = nil },
		"unnamed loader":           func(r *Rule) { r.Loaders = append(r.Loaders, Loader{}) },
		"repeated loader":          func(r *Rule) { r.Loaders = append(r.Loaders, Loader{Name: "forge"}) },
		"no images":                func(r *Rule) { r.Images = nil },
		"range without image":      func(r *Rule) { r.Images[0].Image = "" },
		"open range not last":      func(r *Rule) { r.Images[1].Below = "" },
		"bounded last range":       func(r *Rule) { r.Images[3].Below = "27" },
		"bound does not parse":     func(r *Rule) { r.Images[0].Below = "one" },
		"release bound with tag":   func(r *Rule) { r.Images[0].Below = "1.17-pre1" },
		"bounds do not increase":   func(r *Rule) { r.Images[1].Below = "1.16" },
		"snapshot bound letter":    func(r *Rule) { r.SnapshotImages[0].Below = "21w19a" },
		"snapshot bound release":   func(r *Rule) { r.SnapshotImages[0].Below = "1.17" },
	}
	for name, mutate := range cases {
		r := minecraftRule()
		mutate(r)
		if err := CheckRule(*r); !errors.Is(err, ErrInvalidRule) {
			t.Errorf("%s: err = %v, want ErrInvalidRule", name, err)
		}
	}
	// Portable syntax that must pass: (?:...) groups and the allowed escapes.
	ok := minecraftRule()
	ok.Pattern = `^(?:\d+\.\w+|\s?[a-z]\-\/)$`
	if err := CheckRule(*ok); err != nil {
		t.Errorf("portable pattern refused: %v", err)
	}
}
