package controller

import (
	"strconv"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func uploadUserTarget(user int64) uploadTarget {
	tmpl := secBackupTemplate(nil)
	tmpl.Spec.Security = &gameplanev1alpha1.GameSecuritySpec{RunAsUser: &user, RunAsGroup: &user}
	return uploadTarget{
		gs:      &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "smp", Namespace: "games", UID: "gs-uid"}},
		tmpl:    tmpl,
		volumes: []uploadVolume{{LogicalName: uploadPrimaryLogicalName, ClaimName: "smp-data"}},
	}
}

func uploadUserClaim(rs *gameplanev1alpha1.Restore, user string) *corev1.PersistentVolumeClaim {
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: uploadObjectName(rs, uploadStagingSuffix), Namespace: rs.Namespace}}
	if user != "" {
		claim.Annotations = map[string]string{uploadReceiverUserAnnotation: user}
	}
	return claim
}

func TestUploadReceiverRunsAsGameUserAndRecordsIt(t *testing.T) {
	rs := topFolderRestore("plain", "", nil)
	name := uploadObjectName(rs, uploadReceiverSuffix)
	// The restore's own TLS Secret keeps the receiver setup from needing the CA.
	tls := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: rs.Namespace, UID: "tls"}}
	scheme := wipeScheme(t)
	if err := controllerutil.SetControllerReference(rs, tls, scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tls).Build()
	r := &RestoreReconciler{Client: c, Scheme: c.Scheme(), AgentImage: "agent:test"}
	if err := r.ensureUploadReceiver(t.Context(), rs, uploadUserTarget(1000), "standard", nil); err != nil {
		t.Fatal(err)
	}
	var pod corev1.Pod
	if err := c.Get(t.Context(), types.NamespacedName{Namespace: rs.Namespace, Name: name}, &pod); err != nil {
		t.Fatal(err)
	}
	sc := pod.Spec.SecurityContext
	if *sc.RunAsUser != 1000 || *sc.RunAsGroup != 1000 || *sc.FSGroup != uploadRunAsID {
		t.Errorf("receiver user/group/fsGroup = %d/%d/%d, want 1000/1000/%d", *sc.RunAsUser, *sc.RunAsGroup, *sc.FSGroup, uploadRunAsID)
	}
	if got := *pod.Spec.Containers[0].SecurityContext.RunAsUser; got != 1000 {
		t.Errorf("receiver container user = %d, want 1000", got)
	}
	user, recorded, err := r.uploadReceiverUser(t.Context(), rs)
	if err != nil || !recorded || user != 1000 {
		t.Errorf("recorded user = %d (%v), err %v, want 1000", user, recorded, err)
	}
}

func TestUploadCopyRunAs(t *testing.T) {
	cases := []struct {
		name     string
		recorded string
		wantUser int64
		refused  bool
	}{
		{name: "same user", recorded: "1000", wantUser: 1000},
		{name: "received before the user was recorded", wantUser: uploadRunAsID},
		{name: "user changed since receive", recorded: strconv.FormatInt(uploadRunAsID, 10), wantUser: uploadRunAsID, refused: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rs := topFolderRestore("plain", "", nil)
			target := uploadUserTarget(1000)
			c := fake.NewClientBuilder().WithScheme(wipeScheme(t)).WithObjects(uploadUserClaim(rs, tc.recorded)).Build()
			r := &RestoreReconciler{Client: c, AgentImage: "agent:test"}
			runAs, reason, err := r.uploadCopyRunAs(t.Context(), rs, target)
			if err != nil {
				t.Fatal(err)
			}
			if (reason != "") != tc.refused {
				t.Fatalf("reason = %q, refused want %v", reason, tc.refused)
			}
			fsGroup := int64(2000)
			pod := r.buildUploadCopyPod(rs, "copy", target, "plain", nil, &fsGroup)
			runAs.apply(&pod.Spec)
			sc := pod.Spec.SecurityContext
			if *sc.RunAsUser != tc.wantUser || *sc.FSGroup != fsGroup {
				t.Errorf("copy user/fsGroup = %d/%d, want %d/%d", *sc.RunAsUser, *sc.FSGroup, tc.wantUser, fsGroup)
			}
			if got := *pod.Spec.Containers[0].SecurityContext.RunAsUser; got != tc.wantUser {
				t.Errorf("copy container user = %d, want %d", got, tc.wantUser)
			}
			if len(sc.SupplementalGroups) != 0 {
				t.Errorf("supplemental groups = %v, want none", sc.SupplementalGroups)
			}
		})
	}
}
