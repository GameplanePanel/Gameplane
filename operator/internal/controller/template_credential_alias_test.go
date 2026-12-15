package controller

import (
	"strings"
	"testing"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

func aliasTemplate(kind string) *gp.GameTemplate {
	tmpl := &gp.GameTemplate{}
	tmpl.Spec.ConfigSchema = []gp.ConfigField{{Name: "KEY", Type: "string", EnvName: "PRIVATE"}}
	switch kind {
	case "rcon":
		tmpl.Spec.RCON = &gp.RCONSpec{Protocol: "source", PasswordEnv: "PRIVATE"}
	case "provider":
		tmpl.Spec.Capabilities = &gp.CapabilitiesSpec{Mods: &gp.ModsSpec{Registry: &gp.ModRegistrySpec{
			Providers: []gp.ModProvider{{Provider: "curseforge", Modpacks: &gp.ModpackSpec{RefEnv: "OTHER", APIKeyEnv: "PRIVATE"}}},
		}}}
	case "password":
		tmpl.Spec.ConfigSchema[0].Type = "password"
	}
	return tmpl
}

func TestTemplateCredentialAliasAdmission(t *testing.T) {
	for _, kind := range []string{"rcon", "provider", "password"} {
		for _, source := range []string{"config", "env", "reference"} {
			t.Run(kind+"/"+source, func(t *testing.T) {
				gs, _ := rconForeignFixture()
				switch source {
				case "config":
					gs.Spec.Config = map[string]string{"KEY": "still-private"}
				case "env":
					gs.Spec.Env = []corev1.EnvVar{{Name: "PRIVATE", Value: "still-private"}}
				case "reference":
					gs.Spec.Env = []corev1.EnvVar{{Name: "PRIVATE", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "still-private"}, Key: "value"}}}}
				}
				old := aliasTemplate(kind)
				check := func(next *gp.GameTemplate, want bool) {
					t.Helper()
					err := validateTemplatePasswordTransition(gs, old, next)
					if (err == nil) != want || err != nil && strings.Contains(err.Error(), "still-private") {
						t.Fatalf("wanted permitted=%v, got %v", want, err)
					}
				}
				same := old.DeepCopy()
				same.Spec.DisplayName = "renamed"
				check(same, true)
				check(aliasTemplate("ordinary"), false)
				other := "rcon"
				if kind == "rcon" {
					other = "provider"
				}
				check(aliasTemplate(other), false)
				if kind == "provider" {
					changed := old.DeepCopy()
					changed.Spec.Capabilities.Mods.Registry.Providers[0].Provider = "other"
					check(changed, false)
				}
				if source == "config" {
					renamed := old.DeepCopy()
					renamed.Spec.ConfigSchema[0].EnvName = "OTHER_KEY"
					check(renamed, false)
				}
				gs.Spec.Env = nil
				gs.Spec.Config = map[string]string{"KEY": ""}
				check(aliasTemplate("ordinary"), true)
			})
		}
	}
}

func TestMaterializedAliasesRemainPrivate(t *testing.T) {
	for _, kind := range []string{"rcon", "provider"} {
		t.Run(kind, func(t *testing.T) {
			gs, _ := rconForeignFixture()
			gs.Spec.Config = map[string]string{"KEY": "sensitive"}
			tmpl := aliasTemplate(kind)
			gs.Annotations = map[string]string{protectedConfigKeysAnnotation: `["KEY"]`}
			if err := validateTemplatePasswordTransition(gs, nil, tmpl); err != nil {
				t.Fatal(err)
			}
			mc, err := materializeConfig(gs, tmpl)
			if err != nil {
				t.Fatal(err)
			}
			if len(mc.env) != 1 || mc.env[0].Value != "" || mc.env[0].ValueFrom == nil || mc.env[0].ValueFrom.SecretKeyRef == nil ||
				mc.env[0].ValueFrom.SecretKeyRef.Name != configSecretName(gs) || mc.env[0].ValueFrom.SecretKeyRef.Key != "KEY" || string(mc.secretData["KEY"]) != "sensitive" {
				t.Fatal("credential alias did not resolve through the private Secret")
			}
			for _, typ := range []string{"int", "enum", "bool"} {
				tmpl.Spec.ConfigSchema[0].Type = typ
				tmpl.Spec.ConfigSchema[0].Enum = []string{"confidential"}
				_, err := materializeConfig(gs, tmpl)
				if err == nil || strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), "confidential") {
					t.Fatalf("%s: rejected private input reached status or succeeded: %v", typ, err)
				}
			}
		})
	}
}

func TestCredentialBoundsUseBytesAndPrivateErrors(t *testing.T) {
	gs, _ := rconForeignFixture()
	gs.Spec.Config = map[string]string{"KEY": "éé"}
	tmpl := aliasTemplate("provider")
	minimum, maximum := int32(4), int32(4)
	tmpl.Spec.ConfigSchema[0].MinLength = &minimum
	tmpl.Spec.ConfigSchema[0].MaxLength = &maximum
	if _, err := materializeConfig(gs, tmpl); err != nil {
		t.Fatalf("four bytes should fit: %v", err)
	}
	for _, v := range []string{"éa", "ééa"} {
		gs.Spec.Config["KEY"] = v
		if _, err := materializeConfig(gs, tmpl); err == nil || !strings.Contains(err.Error(), "4 bytes") || strings.Contains(err.Error(), v) {
			t.Fatalf("expected private length diagnostic, got %v", err)
		}
	}
	gs.Spec.Config["KEY"] = "éé"
	tmpl.Spec.ConfigFiles = []gp.ConfigFile{{Path: "server.cfg", Template: "{{ .Values.KEY }}{{ .Values.ABSENT }}"}}
	if _, err := materializeConfig(gs, tmpl); err == nil || !strings.Contains(err.Error(), "render template") || strings.Contains(err.Error(), "ABSENT") || strings.Contains(err.Error(), "éé") {
		t.Fatalf("unsafe template error: %v", err)
	}
}

func TestAdoptedRemovalCannotPublishCredential(t *testing.T) {
	gs, _ := rconForeignFixture()
	gs.Annotations = map[string]string{gp.ModpackAdoptedAnnotation: "true", gp.ModpackRemoveAnnotation: `{"requestId":"remove"}`}
	gs.Spec.Env = []corev1.EnvVar{{Name: "PRIVATE", Value: "sensitive"}}
	for _, kind := range []string{"provider", "password", "rcon", "ordinary"} {
		tmpl := aliasTemplate(kind)
		if tmpl.Spec.Capabilities == nil {
			tmpl.Spec.Capabilities = &gp.CapabilitiesSpec{Mods: &gp.ModsSpec{Registry: &gp.ModRegistrySpec{}}}
		}
		reg := tmpl.Spec.Capabilities.Mods.Registry
		reg.Providers = append(reg.Providers, gp.ModProvider{Provider: "other", Modpacks: &gp.ModpackSpec{RefEnv: "PRIVATE"}})
		ref := modpackAdoptedRemovalRef(gs, tmpl)
		if kind == "ordinary" {
			if ref == nil || ref.Project != "sensitive" {
				t.Fatal("ordinary legacy project lost")
			}
		} else if ref != nil && ref.Project != "unknown" {
			t.Fatal("credential exposed as a project")
		}
	}
}
