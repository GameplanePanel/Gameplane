package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestModulesHeldCollector(t *testing.T) {
	module := func(name string, held *gameplanev1alpha1.HeldModuleUpdate) *gameplanev1alpha1.Module {
		return &gameplanev1alpha1.Module{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: gameplanev1alpha1.ModuleStatus{HeldUpdate: held}}
	}
	cl := fake.NewClientBuilder().WithScheme(metricsScheme(t)).WithObjects(
		module("a", nil), module("b", &gameplanev1alpha1.HeldModuleUpdate{Version: "2.0.0", Reason: gameplanev1alpha1.HeldImportantNotes}),
	).Build()
	if got := gatherSamples(t, NewModulesHeldCollector(cl)); len(got) != 1 || got["gameplane_modules_held{}"] != 1 {
		t.Errorf("samples = %v", got)
	}
}
