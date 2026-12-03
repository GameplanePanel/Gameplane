package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func secRunAsTemplate(user, group *int64) *gameplanev1alpha1.GameTemplate {
	return &gameplanev1alpha1.GameTemplate{Spec: gameplanev1alpha1.GameTemplateSpec{
		Security: &gameplanev1alpha1.GameSecuritySpec{RunAsUser: user, RunAsGroup: group},
	}}
}

// A backup or restore job runs as the game's user, so files only their owner
// may read (Minecraft's level.dat) are readable. Root and the image default
// keep the standard user.
func TestAppliedBackupRunAs(t *testing.T) {
	cases := []struct {
		name      string
		tmpl      *gameplanev1alpha1.GameTemplate
		override  *gameplanev1alpha1.GameServerSecuritySpec
		wantNil   bool
		wantUser  int64
		wantGroup *int64
	}{
		{name: "template user", tmpl: secRunAsTemplate(secSettingsInt64(1000), nil), wantUser: 1000},
		{name: "template user and group", tmpl: secRunAsTemplate(secSettingsInt64(1000), secSettingsInt64(1001)), wantUser: 1000, wantGroup: secSettingsInt64(1001)},
		{name: "root group is not taken", tmpl: secRunAsTemplate(secSettingsInt64(1000), secSettingsInt64(0)), wantUser: 1000},
		{
			name:     "server override wins",
			tmpl:     secRunAsTemplate(secSettingsInt64(1000), nil),
			override: &gameplanev1alpha1.GameServerSecuritySpec{RunAsUser: &gameplanev1alpha1.SecurityIDOverride{Value: secSettingsInt64(2000)}},
			wantUser: 2000,
		},
		{name: "image default keeps the standard user", tmpl: secRunAsTemplate(nil, nil), wantNil: true},
		{name: "root keeps the standard user", tmpl: secRunAsTemplate(secSettingsInt64(0), nil), wantNil: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// No StatefulSet: the server never started, so the desired settings apply.
			gs := &gameplanev1alpha1.GameServer{
				ObjectMeta: metav1.ObjectMeta{Name: "smp", Namespace: "games", UID: types.UID("secbackup-runas-uid")},
				Spec:       gameplanev1alpha1.GameServerSpec{Security: tc.override},
			}
			c := fake.NewClientBuilder().WithScheme(testScheme(t)).Build()
			got, err := appliedBackupRunAs(context.Background(), c, gs, tc.tmpl)
			if err != nil {
				t.Fatalf("appliedBackupRunAs: %v", err)
			}
			if tc.wantNil {
				if got != nil {
					t.Fatalf("appliedBackupRunAs = %+v, want nil", got)
				}
				return
			}
			if got == nil || got.User != tc.wantUser {
				t.Fatalf("appliedBackupRunAs = %+v, want user %d", got, tc.wantUser)
			}
			switch {
			case tc.wantGroup == nil && got.Group != nil:
				t.Fatalf("group = %d, want none", *got.Group)
			case tc.wantGroup != nil && (got.Group == nil || *got.Group != *tc.wantGroup):
				t.Fatalf("group = %v, want %d", got.Group, *tc.wantGroup)
			}
		})
	}
}

func TestBackupRunAsApply(t *testing.T) {
	build := func() corev1.PodSpec {
		return corev1.PodSpec{
			SecurityContext: buildBackupPodSecurityContext(secBackupTemplate(nil), secSettingsInt64(3000)),
			InitContainers:  []corev1.Container{{Name: "restic-init", SecurityContext: resticContainerSecurityContext()}},
			Containers:      []corev1.Container{{Name: "restic", SecurityContext: resticContainerSecurityContext()}},
		}
	}

	t.Run("nil changes nothing", func(t *testing.T) {
		spec := build()
		var runAs *backupRunAs
		runAs.apply(&spec)
		if *spec.SecurityContext.RunAsUser != 65532 || *spec.Containers[0].SecurityContext.RunAsUser != 65532 {
			t.Fatalf("standard user changed: pod %d, container %d", *spec.SecurityContext.RunAsUser, *spec.Containers[0].SecurityContext.RunAsUser)
		}
	})

	t.Run("user without group", func(t *testing.T) {
		spec := build()
		(&backupRunAs{User: 1000}).apply(&spec)
		assertBackupRunAs(t, &spec, 1000, 1000)
	})

	t.Run("user with group", func(t *testing.T) {
		spec := build()
		(&backupRunAs{User: 1000, Group: secSettingsInt64(1001)}).apply(&spec)
		assertBackupRunAs(t, &spec, 1000, 1001)
	})
}

func assertBackupRunAs(t *testing.T, spec *corev1.PodSpec, user, group int64) {
	t.Helper()
	sc := spec.SecurityContext
	if sc.RunAsUser == nil || *sc.RunAsUser != user || sc.RunAsGroup == nil || *sc.RunAsGroup != group {
		t.Fatalf("pod runs as %v:%v, want %d:%d", sc.RunAsUser, sc.RunAsGroup, user, group)
	}
	// The hardening and the filesystem group stay as built.
	if sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot || sc.FSGroup == nil || *sc.FSGroup != 3000 {
		t.Fatalf("pod hardening changed: nonRoot %v, fsGroup %v", sc.RunAsNonRoot, sc.FSGroup)
	}
	for _, c := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
		csc := c.SecurityContext
		if csc.RunAsUser == nil || *csc.RunAsUser != user {
			t.Fatalf("container %s runs as %v, want %d", c.Name, csc.RunAsUser, user)
		}
		if csc.RunAsNonRoot == nil || !*csc.RunAsNonRoot || csc.AllowPrivilegeEscalation == nil || *csc.AllowPrivilegeEscalation {
			t.Fatalf("container %s hardening changed", c.Name)
		}
	}
}
