package controller

import (
	"context"
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// A removal finished before status.modpack.wipeVolume existed keeps its wipe
// init. The volume must come from that init, or a later version change would
// empty another mods volume.
func TestModpackBackfillWipeVolumeFromLiveWorkload(t *testing.T) {
	const removed = "mods-removed-pack"
	wipe := corev1.Container{Name: modpackWipeInitName, VolumeMounts: []corev1.VolumeMount{{Name: removed, MountPath: "/data/mods"}}}
	other := corev1.Container{Name: "other", VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data"}}}
	cases := []struct {
		name    string
		missing bool
		foreign bool
		inits   []corev1.Container
		want    string
	}{
		{name: "wipe init names the volume", inits: []corev1.Container{other, wipe}, want: removed},
		{name: "no wipe init", inits: []corev1.Container{other}},
		{name: "workload of a previous server", foreign: true, inits: []corev1.Container{wipe}},
		{name: "no workload", missing: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			r, gs, tmpl := revisionFixture(t)
			if err := r.patchModpackStatus(ctx, gs, &gp.GameServerModpackStatus{Phase: gp.ModpackPhaseApplied, ObservedGeneration: 1}); err != nil {
				t.Fatal(err)
			}
			if !tc.missing {
				ss := wipeStoppedSet(gs)
				ss.Spec.Template.Spec.InitContainers = tc.inits
				if tc.foreign {
					ss.OwnerReferences[0].UID = "previous"
				}
				if err := r.Create(ctx, ss); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.reconcileModpackChange(ctx, gs, tmpl); err != nil {
				t.Fatal(err)
			}
			var live gp.GameServer
			if err := r.Get(ctx, client.ObjectKeyFromObject(gs), &live); err != nil {
				t.Fatal(err)
			}
			if st := live.Status.Modpack; st == nil || st.WipeVolume != tc.want || st.Phase != gp.ModpackPhaseApplied || st.ObservedGeneration != 1 {
				t.Fatalf("status.modpack = %+v, want Applied at generation 1 with wipeVolume %q", st, tc.want)
			}
		})
	}
}

// An unreadable workload must stop the pass: rendering without the volume
// could empty the wrong one.
func TestModpackBackfillWipeVolumeReturnsReadFailure(t *testing.T) {
	ctx := t.Context()
	r, gs, tmpl := revisionFixture(t)
	if err := r.patchModpackStatus(ctx, gs, &gp.GameServerModpackStatus{Phase: gp.ModpackPhaseApplied}); err != nil {
		t.Fatal(err)
	}
	readFailure := apierrors.NewServiceUnavailable("workload read unavailable")
	r.APIReader = interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, workload := obj.(*appsv1.StatefulSet); workload {
			return readFailure
		}
		return c.Get(ctx, key, obj, opts...)
	}})
	if err := r.reconcileModpackChange(ctx, gs, tmpl); !errors.Is(err, readFailure) {
		t.Fatalf("workload read failure was not returned: %v", err)
	}
}
