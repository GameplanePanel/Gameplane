package gameaction

import (
	"encoding/hex"
	"slices"
	"testing"
)

func TestDefinitionBindsReviewedCommandsAndParameterContract(t *testing.T) {
	commands := []string{"save", "announce {{.Params.mode}}"}
	param := Param{Name: "mode", Type: "enum", Default: "quiet", Enum: []string{"quiet", "public"}, Required: true}
	digest := Definition(commands, []Param{param})
	raw, err := hex.DecodeString(digest)
	if err != nil || len(raw) != 32 {
		t.Fatalf("invalid definition digest %q", digest)
	}
	for name, change := range map[string]func(*Param){
		"name":     func(p *Param) { p.Name = "other" },
		"type":     func(p *Param) { p.Type = "string" },
		"default":  func(p *Param) { p.Default = "public" },
		"choices":  func(p *Param) { p.Enum = []string{"quiet"} },
		"required": func(p *Param) { p.Required = false },
	} {
		p := param
		change(&p)
		if Definition(commands, []Param{p}) == digest {
			t.Errorf("a change to %s retained the reviewed digest", name)
		}
	}
	for _, updated := range [][]string{{commands[1], commands[0]}, {commands[0]}, {"announce"}} {
		if Definition(updated, []Param{param}) == digest {
			t.Errorf("command change %q retained the reviewed digest", updated)
		}
	}
}

func TestDefinitionIgnoresPresentationAndNormalizesEmptyParameters(t *testing.T) {
	commands := []string{"save"}
	if Definition(commands, nil) != Definition(commands, []Param{}) {
		t.Fatal("absent and empty parameter lists produced different definitions")
	}
	params := []Param{{Name: "comment", DisplayName: "Comment", Description: "Shown to players", Type: "string", Enum: []string{}}}
	original := params[0]
	stripped := []Param{{Name: "comment", Type: "string"}}
	if Definition(commands, params) != Definition(commands, stripped) {
		t.Fatal("presentation or empty enum changed the reviewed definition")
	}
	if params[0].DisplayName != original.DisplayName || params[0].Description != original.Description || params[0].Enum == nil || !slices.Equal(params[0].Enum, original.Enum) {
		t.Fatal("computing a definition changed the caller's parameters")
	}
}
