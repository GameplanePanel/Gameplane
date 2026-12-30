package controller

import (
	"testing"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

func TestWorkloadProfile(t *testing.T) {
	full := &gameplanev1alpha1.GameSecuritySpec{RunAsUser: secInt(1000), RunAsGroup: secInt(1000), FSGroup: secInt(1000)}
	imageDefault := &gameplanev1alpha1.GameServerSecuritySpec{
		RunAsUser: &gameplanev1alpha1.SecurityIDOverride{UseImageDefault: secBool(true)},
	}
	for _, tc := range []struct {
		name              string
		restricted, allow bool
		tmpl              *gameplanev1alpha1.GameSecuritySpec
		server            *gameplanev1alpha1.GameServerSecuritySpec
		want              string
		refused           bool
	}{
		{name: "off", tmpl: nil, want: ""},
		{name: "allow alone changes nothing", allow: true, tmpl: nil, want: ""},
		{name: "enforced refuses a game without a user", restricted: true, tmpl: nil, want: workloadProfileRestricted, refused: true},
		{name: "enforced accepts a full identity", restricted: true, tmpl: full, want: workloadProfileRestricted},
		{name: "no security block runs as the image user", restricted: true, allow: true, tmpl: nil, want: workloadProfileImageDefault},
		{name: "only fsGroup runs as the image user", restricted: true, allow: true, tmpl: &gameplanev1alpha1.GameSecuritySpec{FSGroup: secInt(1000)}, want: workloadProfileImageDefault},
		{name: "a full identity stays Restricted", restricted: true, allow: true, tmpl: full, want: workloadProfileRestricted},
		{name: "a server that asks for the image user", restricted: true, allow: true, tmpl: full, server: imageDefault, want: workloadProfileImageDefault},
		{name: "a server that sets the missing user", restricted: true, allow: true, tmpl: &gameplanev1alpha1.GameSecuritySpec{FSGroup: secInt(1000)},
			server: &gameplanev1alpha1.GameServerSecuritySpec{RunAsUser: &gameplanev1alpha1.SecurityIDOverride{Value: secInt(1000)}}, want: workloadProfileRestricted},
		{name: "an explicit root user is still refused", restricted: true, allow: true, tmpl: &gameplanev1alpha1.GameSecuritySpec{RunAsUser: secInt(0), FSGroup: secInt(1000)}, want: workloadProfileRestricted, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &GameServerReconciler{RestrictedWorkloads: tc.restricted, AllowImageDefaultUser: tc.allow}
			sec := resolveGameSecurity(secTemplate(tc.tmpl), secServer(tc.server))
			if got := r.workloadProfile(sec); got != tc.want {
				t.Errorf("workloadProfile() = %q, want %q", got, tc.want)
			}
			if err := r.validateWorkloadIdentity(sec); (err != nil) != tc.refused {
				t.Errorf("validateWorkloadIdentity() = %v, want refused %v", err, tc.refused)
			}
		})
	}
}

func TestWorkloadModeChanged(t *testing.T) {
	for _, tc := range []struct {
		name              string
		restricted, allow bool
		prior             string
		want              bool
	}{
		{name: "off stays off", want: false},
		{name: "turned off", prior: workloadProfileRestricted, want: true},
		{name: "turned off for an image-default game", prior: workloadProfileImageDefault, want: true},
		{name: "off to auto", restricted: true, allow: true, want: true},
		{name: "off to enforced", restricted: true, want: true},
		{name: "auto keeps a Restricted game", restricted: true, allow: true, prior: workloadProfileRestricted, want: false},
		{name: "auto keeps an image-default game", restricted: true, allow: true, prior: workloadProfileImageDefault, want: false},
		{name: "enforced keeps a Restricted game", restricted: true, prior: workloadProfileRestricted, want: false},
		{name: "auto to enforced replaces an image-default game", restricted: true, prior: workloadProfileImageDefault, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &GameServerReconciler{RestrictedWorkloads: tc.restricted, AllowImageDefaultUser: tc.allow}
			if got := r.workloadModeChanged(tc.prior); got != tc.want {
				t.Errorf("workloadModeChanged(%q) = %v, want %v", tc.prior, got, tc.want)
			}
		})
	}
}

func TestRunningGameSecurity(t *testing.T) {
	saved := resolveGameSecurity(
		secTemplate(&gameplanev1alpha1.GameSecuritySpec{RunAsUser: secInt(1000), FSGroup: secInt(3000)}),
		secServer(&gameplanev1alpha1.GameServerSecuritySpec{RunAsUser: &gameplanev1alpha1.SecurityIDOverride{UseImageDefault: secBool(true)}}))
	running := &corev1.PodSpec{Containers: []corev1.Container{
		{Name: "agent", SecurityContext: &corev1.SecurityContext{RunAsUser: secInt(65532)}},
		{Name: gameContainerName, SecurityContext: &corev1.SecurityContext{RunAsUser: secInt(1000), RunAsGroup: secInt(3000)}},
	}}
	got := runningGameSecurity(saved, running)
	if got.RunAsUser.Value == nil || *got.RunAsUser.Value != 1000 || got.RunAsGroup.Value == nil || *got.RunAsGroup.Value != 3000 {
		t.Errorf("runningGameSecurity() = %+v, want the running game's ids", got)
	}
	if saved.RunAsUser.Value != nil {
		t.Error("runningGameSecurity() changed its input")
	}
}
