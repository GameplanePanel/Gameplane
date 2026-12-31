package controller

import (
	"testing"

	"k8s.io/utils/ptr"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// TestNewVolumeStorageClass pins the order in which a new volume gets its class.
func TestNewVolumeStorageClass(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		server, data, template, installed string
		want                              *string
	}{
		{name: "a later volume follows the data volume, whatever the server names now", server: "own", data: "data", template: "tmpl", installed: "install", want: ptr.To("data")},
		{name: "the server's own class comes before the template", server: "own", template: "tmpl", installed: "install", want: ptr.To("own")},
		{name: "a later volume follows the data volume before a changed default", data: "data", template: "tmpl", installed: "install", want: ptr.To("data")},
		{name: "the template comes before the install default", template: "tmpl", installed: "install", want: ptr.To("tmpl")},
		{name: "the install default", installed: "install", want: ptr.To("install")},
		{name: "nothing set leaves the cluster default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gs, tmpl := &gameplanev1alpha1.GameServer{}, &gameplanev1alpha1.GameTemplate{}
			if tc.server != "" {
				gs.Spec.Storage = &gameplanev1alpha1.GameStorageSpec{StorageClassName: ptr.To(tc.server)}
			}
			if tc.template != "" {
				tmpl.Spec.Storage.StorageClassName = ptr.To(tc.template)
			}
			r := &GameServerReconciler{DefaultStorageClassName: tc.installed}
			got := r.newVolumeStorageClass(gs, tmpl, tc.data)
			if ptr.Deref(got, "<none>") != ptr.Deref(tc.want, "<none>") {
				t.Fatalf("class = %q, want %q", ptr.Deref(got, "<none>"), ptr.Deref(tc.want, "<none>"))
			}
		})
	}
}
