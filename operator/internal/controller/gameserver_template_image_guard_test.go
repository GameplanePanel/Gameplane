package controller

import (
	"errors"
	"strings"
	"testing"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func templateImageFixture(image string, versions ...gameplanev1alpha1.GameVersion) *gameplanev1alpha1.GameTemplate {
	tmpl := &gameplanev1alpha1.GameTemplate{}
	tmpl.Spec.Image = image
	tmpl.Spec.Versions = versions
	return tmpl
}

func assertImageRejected(t *testing.T, err error, want string) {
	t.Helper()
	var rejected workloadPolicyRejection
	if !errors.As(err, &rejected) {
		t.Fatalf("got %v (%T), want a workloadPolicyRejection", err, err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err.Error(), want)
	}
}

// Proves a template image outside the allowlist is refused as a
// workloadPolicyRejection (the AZ-1 bypass: operator-written template).
func TestValidateTemplateImagesRefusesTemplateImageOutsideList(t *testing.T) {
	r := &GameServerReconciler{AllowedImageRegistries: []string{"ghcr.io/gameplanepanel"}}
	tmpl := templateImageFixture("evil.example/miner:latest")
	assertImageRejected(t, r.validateTemplateImages(&gameplanev1alpha1.GameServer{}, tmpl), "template spec.image")
}

// Proves a template image inside the allowlist is accepted.
func TestValidateTemplateImagesAllowsTemplateImageInsideList(t *testing.T) {
	r := &GameServerReconciler{AllowedImageRegistries: []string{"ghcr.io/gameplanepanel", "docker.io/itzg"}}
	for _, image := range []string{"ghcr.io/gameplanepanel/valheim:1", "itzg/minecraft-server:java21"} {
		if err := r.validateTemplateImages(&gameplanev1alpha1.GameServer{}, templateImageFixture(image)); err != nil {
			t.Errorf("image %q refused: %v", image, err)
		}
	}
}

// Proves the selected version's image is checked: an explicit spec.version
// and the default version both refuse an image outside the list, even when
// the template's own image is allowed.
func TestValidateTemplateImagesRefusesVersionImageOutsideList(t *testing.T) {
	r := &GameServerReconciler{AllowedImageRegistries: []string{"ghcr.io/gameplanepanel"}}
	tmpl := templateImageFixture("ghcr.io/gameplanepanel/game:1",
		gameplanev1alpha1.GameVersion{ID: "stable", Image: "ghcr.io/gameplanepanel/game:2", Default: true},
		gameplanev1alpha1.GameVersion{ID: "bad", Image: "evil.example/miner:1"},
	)
	gs := &gameplanev1alpha1.GameServer{}
	gs.Spec.Version = "bad"
	assertImageRejected(t, r.validateTemplateImages(gs, tmpl), `template version "bad" image`)

	// The default version is allowed, so a server that does not select "bad" starts.
	if err := r.validateTemplateImages(&gameplanev1alpha1.GameServer{}, tmpl); err != nil {
		t.Fatalf("default version inside the list refused: %v", err)
	}

	// A default version outside the list is refused without spec.version.
	tmpl.Spec.Versions[0].Image = "evil.example/miner:2"
	assertImageRejected(t, r.validateTemplateImages(&gameplanev1alpha1.GameServer{}, tmpl), `template version "stable" image`)
}

// Proves an empty allowlist keeps today's behaviour: nothing is restricted,
// including a template agent image and a bad version image.
func TestValidateTemplateImagesEmptyListAllowsAll(t *testing.T) {
	r := &GameServerReconciler{}
	tmpl := templateImageFixture("evil.example/miner:latest",
		gameplanev1alpha1.GameVersion{ID: "v", Image: "evil.example/miner:2", Default: true})
	tmpl.Spec.Agent = &gameplanev1alpha1.AgentSpec{Image: "evil.example/agent:1"}
	if err := r.validateTemplateImages(&gameplanev1alpha1.GameServer{}, tmpl); err != nil {
		t.Fatalf("an empty allowlist must leave template images open: %v", err)
	}
}

// Proves the template's agent image override is checked even when the game
// image is allowed, and that an allowed agent image passes.
func TestValidateTemplateImagesChecksAgentImage(t *testing.T) {
	r := &GameServerReconciler{AllowedImageRegistries: []string{"ghcr.io/gameplanepanel"}}
	tmpl := templateImageFixture("ghcr.io/gameplanepanel/game:1")
	tmpl.Spec.Agent = &gameplanev1alpha1.AgentSpec{Image: "evil.example/agent:1"}
	assertImageRejected(t, r.validateTemplateImages(&gameplanev1alpha1.GameServer{}, tmpl), "template spec.agent.image")

	tmpl.Spec.Agent.Image = "ghcr.io/gameplanepanel/agent:1"
	if err := r.validateTemplateImages(&gameplanev1alpha1.GameServer{}, tmpl); err != nil {
		t.Fatalf("allowed agent image refused: %v", err)
	}
}

// Proves spec.image wins: when the server overrides the image, the template's
// game image is not what runs, so it is not checked here (validateImageOverride
// covers the override), while an unknown spec.version is left to resolveVersion.
func TestValidateTemplateImagesSkipsGameImageWhenOverridden(t *testing.T) {
	r := &GameServerReconciler{AllowedImageRegistries: []string{"ghcr.io/gameplanepanel"}}
	gs := &gameplanev1alpha1.GameServer{}
	gs.Spec.Image = "ghcr.io/gameplanepanel/fork:1"
	if err := r.validateTemplateImages(gs, templateImageFixture("evil.example/miner:latest")); err != nil {
		t.Fatalf("overridden game image must not be checked against the template image: %v", err)
	}
	gs = &gameplanev1alpha1.GameServer{}
	gs.Spec.Version = "nope"
	tmpl := templateImageFixture("ghcr.io/gameplanepanel/game:1", gameplanev1alpha1.GameVersion{ID: "v", Image: "ghcr.io/gameplanepanel/game:2"})
	if err := r.validateTemplateImages(gs, tmpl); err != nil {
		t.Fatalf("unknown version is reported by resolveVersion, not this guard: %v", err)
	}
}
