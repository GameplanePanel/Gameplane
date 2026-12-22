package controller

import (
	"testing"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestGameTerminationGracePeriod(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		server, template, want *int64
	}{
		{name: "unset keeps the Kubernetes default"},
		{name: "template value", template: ptrTo(int64(120)), want: ptrTo(int64(120))},
		{name: "server value", server: ptrTo(int64(45)), want: ptrTo(int64(45))},
		{name: "server wins over template", server: ptrTo(int64(10)), template: ptrTo(int64(120)), want: ptrTo(int64(10))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gs := &gameplanev1alpha1.GameServer{}
			gs.Spec.TerminationGracePeriodSeconds = tc.server
			tmpl := &gameplanev1alpha1.GameTemplate{}
			tmpl.Spec.TerminationGracePeriodSeconds = tc.template
			got := gameTerminationGracePeriod(gs, tmpl)
			switch {
			case got == nil && tc.want == nil:
			case got == nil || tc.want == nil || *got != *tc.want:
				t.Errorf("gameTerminationGracePeriod() = %v, want %v", got, tc.want)
			}
		})
	}
}
