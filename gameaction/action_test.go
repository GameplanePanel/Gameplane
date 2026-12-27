package gameaction

import (
	"errors"
	"strings"
	"testing"
)

func TestResolve_Defaults(t *testing.T) {
	decls := []Param{
		{Name: "kind", Type: "enum", Enum: []string{"clear", "rain"}, Default: "clear"},
		{Name: "secs", Type: "int", Default: "60"},
		{Name: "hard", Type: "bool", Default: "false"},
	}
	got, err := Resolve(decls, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := map[string]string{"kind": "clear", "secs": "60", "hard": "false"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("got[%q] = %q, want %q", k, got[k], v)
		}
	}
}

func TestResolveScopedChecksEveryArgument(t *testing.T) {
	decl := Param{Name: "seconds", Type: "int", Default: "1"}
	params := []Param{decl}
	for _, values := range []map[string]string{nil, {"seconds": ""}, {"seconds": "1"}} {
		if got, err := ResolveScoped(params, values); err != nil || got["seconds"] != "1" {
			t.Fatalf("declared parameters: %v, %v", got, err)
		}
	}
	for _, values := range []map[string]string{{"target": "unrelated"}, {"Seconds": "1"}, {"extra": ""}, {"seconds": "bad"}} {
		if _, err := ResolveScoped(params, values); err == nil {
			t.Errorf("accepted invalid arguments: %v", values)
		}
	}
	for _, invalid := range [][]Param{{{}}, {decl, decl}} {
		if _, err := ResolveScoped(invalid, nil); err == nil {
			t.Errorf("accepted ambiguous declaration: %v", invalid)
		}
	}
}

func TestResolve_RequiredMissing(t *testing.T) {
	decls := []Param{{Name: "message", Type: "string", Required: true}}
	if _, err := Resolve(decls, nil); err == nil {
		t.Fatal("Resolve: want error for missing required param")
	}
	if _, err := Resolve(decls, map[string]string{"message": "   "}); err == nil {
		t.Fatal("Resolve: want error for whitespace-only required param")
	}
}

func TestResolve_RequiredExplicitEmptyIgnoresDefault(t *testing.T) {
	// A required param given an explicitly empty value must be rejected,
	// not silently filled in with the declared default: the default only
	// covers a *missing* value.
	decls := []Param{{Name: "m", Type: "string", Required: true, Default: "hello"}}
	if _, err := Resolve(decls, map[string]string{"m": ""}); err == nil {
		t.Fatal("Resolve: want error for required param explicitly set to empty, even with a default")
	}
	// A missing value still falls back to the default and is accepted.
	got, err := Resolve(decls, nil)
	if err != nil {
		t.Fatalf("Resolve: unexpected error for missing required param with a default: %v", err)
	}
	if got["m"] != "hello" {
		t.Errorf("got[%q] = %q, want %q", "m", got["m"], "hello")
	}
}

func TestResolve_RejectsControlChars(t *testing.T) {
	decls := []Param{{Name: "message", Type: "string"}}
	// The guard's whole job is to stop a param value chaining a second
	// console command, so pin every control-char vector it must reject —
	// not just LF. CR and NUL are command-chaining/injection vectors; DEL
	// (0x7f) is the upper end of the r < 0x20 || r == 0x7f range.
	for _, bad := range []string{"hi\nstop", "hi\rstop", "hi\x00stop", "hi\x1bstop", "hi\x7fstop"} {
		if _, err := Resolve(decls, map[string]string{"message": bad}); err == nil {
			t.Errorf("Resolve(%q): want error for control character", bad)
		}
	}
	// A plain space is NOT a control char and must pass.
	if _, err := Resolve(decls, map[string]string{"message": "hello world"}); err != nil {
		t.Errorf("Resolve(%q): want no error, got %v", "hello world", err)
	}
}

func TestResolve_IntBoolEnum(t *testing.T) {
	cases := []struct {
		name    string
		decl    Param
		val     string
		wantErr bool
	}{
		{"int valid", Param{Name: "secs", Type: "int"}, "42", false},
		{"int invalid", Param{Name: "secs", Type: "int"}, "soon", true},
		{"bool true", Param{Name: "hard", Type: "bool"}, "true", false},
		{"bool false", Param{Name: "hard", Type: "bool"}, "false", false},
		{"bool invalid", Param{Name: "hard", Type: "bool"}, "maybe", true},
		{"enum valid", Param{Name: "kind", Type: "enum", Enum: []string{"clear", "rain"}}, "rain", false},
		{"enum invalid", Param{Name: "kind", Type: "enum", Enum: []string{"clear", "rain"}}, "snow", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Resolve([]Param{tc.decl}, map[string]string{tc.decl.Name: tc.val})
			if (err != nil) != tc.wantErr {
				t.Errorf("Resolve(%q) err = %v, wantErr %v", tc.val, err, tc.wantErr)
			}
		})
	}
}

func TestResolve_TooLong(t *testing.T) {
	decls := []Param{{Name: "message", Type: "string"}}
	long := strings.Repeat("a", 513)
	if _, err := Resolve(decls, map[string]string{"message": long}); err == nil {
		t.Fatal("Resolve: want error for a 513-char string param")
	}
	ok := strings.Repeat("a", 512)
	if _, err := Resolve(decls, map[string]string{"message": ok}); err != nil {
		t.Errorf("Resolve: unexpected error for a 512-char string param: %v", err)
	}
}

func TestResolveRejectsUnsafeDeclaredEnumAndDefault(t *testing.T) {
	for _, bad := range []string{"first\nsecond", "first;second", "quote\""} {
		decls := []Param{{Name: "mode", Type: "enum", Enum: []string{"safe", bad}, Default: bad}}
		for _, values := range []map[string]string{nil, {"mode": bad}} {
			if _, err := Resolve(decls, values); err == nil {
				t.Errorf("accepted unsafe declared enum %q", bad)
			}
		}
		if _, err := Resolve(decls, map[string]string{"mode": "safe"}); err != nil {
			t.Error(err)
		}
	}
}

func TestResolve_TooLongCountsRunesNotBytes(t *testing.T) {
	// The cap is 512 characters (runes), not bytes: a multi-byte value at
	// exactly 512 runes must pass even though it is well over 512 bytes.
	decls := []Param{{Name: "message", Type: "string"}}
	okRunes := strings.Repeat("中", 512) // 512 runes, 1536 bytes
	if _, err := Resolve(decls, map[string]string{"message": okRunes}); err != nil {
		t.Errorf("Resolve: unexpected error for a 512-rune multi-byte string param: %v", err)
	}
	tooManyRunes := strings.Repeat("中", 513) // 513 runes, 1539 bytes
	if _, err := Resolve(decls, map[string]string{"message": tooManyRunes}); err == nil {
		t.Fatal("Resolve: want error for a 513-rune multi-byte string param")
	}
}

func TestCompile_BadTemplate(t *testing.T) {
	if _, err := Compile("broken", "say {{.Params"); err == nil {
		t.Fatal("Compile: want error for malformed template")
	}
}

func TestRender_Params(t *testing.T) {
	cmd, err := Compile("broadcast", "say {{.Params.message}}")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	got, err := cmd.Render(map[string]string{"message": "hi"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "say hi" {
		t.Errorf("Render = %q, want %q", got, "say hi")
	}
}

func TestRender_MissingKey(t *testing.T) {
	cmd, err := Compile("broken", "say {{.Params.nope}}")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if _, err := cmd.Render(map[string]string{"message": "hi"}); err == nil {
		t.Fatal("Render: want error referencing an undeclared key")
	}
}

func TestCheckText(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want error
	}{
		{"empty", "", nil},
		{"plain", "hello world", nil},
		{"unicode", "café 你好", nil},
		{"punctuation allowed", "x-ray (fly) [a/b]: 100% #1, ok? yes!", nil},
		{"newline", "a\nb", ErrControlChar},
		{"carriage return", "a\rb", ErrControlChar},
		{"nul", "a\x00b", ErrControlChar},
		{"esc", "a\x1bb", ErrControlChar},
		{"tab", "a\tb", ErrControlChar},
		{"del", "a\x7fb", ErrControlChar},
		{"semicolon", "a;b", ErrMetaChar},
		{"ampersand", "a&b", ErrMetaChar},
		{"pipe", "a|b", ErrMetaChar},
		{"dollar", "a$b", ErrMetaChar},
		{"backtick", "a`b", ErrMetaChar},
		{"backslash", `a\b`, ErrMetaChar},
		{"double quote", `a"b`, ErrMetaChar},
		{"single quote", "a'b", ErrMetaChar},
		{"control wins over meta (meta first)", "a;b\nc", ErrControlChar},
		{"control wins over meta (control first)", "a\nb;c", ErrControlChar},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CheckText(tc.in); !errors.Is(got, tc.want) {
				t.Errorf("CheckText(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
