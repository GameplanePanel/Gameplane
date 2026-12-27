package controller

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// The wipe Job deletes the game's files, so it runs as the game's user with the
// volume's group. A game without a known user keeps the standard user.
func TestPrepareWipeJobRunsAsGameUser(t *testing.T) {
	withGroup := secRunAsTemplate(secSettingsInt64(1000), secSettingsInt64(1001))
	withGroup.Spec.Security.FSGroup = secSettingsInt64(1002)
	for _, tc := range []struct {
		name                 string
		tmpl                 *gameplanev1alpha1.GameTemplate
		user, group, fsGroup int64
	}{
		{"game user", withGroup, 1000, 1001, 1002},
		{"image default", secRunAsTemplate(nil, nil), 65532, 65532, 65532},
		{"root", secRunAsTemplate(secSettingsInt64(0), nil), 65532, 65532, 65532},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := wipeScheme(t)
			gs := wipeGameServer(true, "tok1")
			c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs, testServerClaim(gs)).Build()
			r := &GameServerReconciler{Client: c, APIReader: c, Scheme: s}
			job, err := r.prepareWipeJob(t.Context(), gs, tc.tmpl, "alpha-wipe", "tok1")
			if err != nil {
				t.Fatalf("prepareWipeJob: %v", err)
			}
			spec := &job.Spec.Template.Spec
			sc := spec.SecurityContext
			if *sc.RunAsUser != tc.user || *sc.RunAsGroup != tc.group || *sc.FSGroup != tc.fsGroup {
				t.Errorf("pod runs as %d:%d with fsGroup %d, want %d:%d with %d",
					*sc.RunAsUser, *sc.RunAsGroup, *sc.FSGroup, tc.user, tc.group, tc.fsGroup)
			}
			if !*sc.RunAsNonRoot {
				t.Error("pod may run as root")
			}
			for _, container := range spec.Containers {
				csc := container.SecurityContext
				if csc.RunAsUser != nil && *csc.RunAsUser != tc.user {
					t.Errorf("container %s runs as %d, want %d", container.Name, *csc.RunAsUser, tc.user)
				}
				if *csc.AllowPrivilegeEscalation {
					t.Errorf("container %s allows privilege escalation", container.Name)
				}
			}
		})
	}
}
