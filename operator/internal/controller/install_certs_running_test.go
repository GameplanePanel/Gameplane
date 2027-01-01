package controller

import (
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
)

// An upgrade must not replace a running game Pod whose agent image stays the
// same: it takes the new parts of the Pod at its next start.
func TestRunningPodOfAnOlderReleaseKeepsItsTemplate(t *testing.T) {
	r, gs, effective := revisionFixture(t)
	r.AgentImage = "agent:pinned"
	apply := func(replicas int32) corev1.PodSpec {
		t.Helper()
		if err := r.reconcileStatefulSet(t.Context(), gs, effective, nil, &materializedConfig{}, replicas); err != nil {
			t.Fatal(err)
		}
		var ss appsv1.StatefulSet
		if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &ss); err != nil {
			t.Fatal(err)
		}
		return ss.Spec.Template.Spec
	}
	apply(1)
	r.InstallCertificates = &InstallCertificates{}
	if !predatesInstallCA(ptrTo(apply(1)), "agent:pinned") {
		t.Fatal("a running Pod got the new volume, which restarts it")
	}
	if !predatesInstallCA(ptrTo(apply(0)), "agent:pinned") {
		t.Fatal("a stopped server changed before its start")
	}
	if predatesInstallCA(ptrTo(apply(1)), "agent:pinned") {
		t.Fatal("the next start did not bring the volume")
	}
	if predatesInstallCA(ptrTo(apply(1)), "agent:pinned") {
		t.Fatal("a running Pod lost the volume again")
	}
}

func TestNewAgentImageBringsTheNewPod(t *testing.T) {
	r, gs, effective := revisionFixture(t)
	r.AgentImage = "agent:old"
	for _, image := range []string{"agent:old", "agent:new"} {
		r.AgentImage = image
		if err := r.reconcileStatefulSet(t.Context(), gs, effective, nil, &materializedConfig{}, 1); err != nil {
			t.Fatal(err)
		}
		r.InstallCertificates = &InstallCertificates{}
	}
	var ss appsv1.StatefulSet
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &ss); err != nil {
		t.Fatal(err)
	}
	if predatesInstallCA(&ss.Spec.Template.Spec, "agent:new") {
		t.Fatal("the new agent runs without the volume")
	}
}

// Files of a diagnostic capture can be kept for longer than a certificate is
// valid.
func TestDiagnosticCertificateIsRenewedWhileItsFilesAreKept(t *testing.T) {
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{
		Name: "cap", Namespace: "games", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"},
	}}
	anchor := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: nodeCaptureName(nc), Namespace: "diagnostics", UID: "anchor-uid", Labels: map[string]string{nodeCaptureUIDLabel: string(nc.UID)},
	}}
	_, certPEM, keyPEM, err := pki.NewCA("install", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r := nodeReconcilerFixture(t, nc, anchor, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "system", Name: "ca"}, Data: map[string][]byte{"ca.crt": certPEM, "ca.key": keyPEM},
	})
	r.InstallCertificates = &InstallCertificates{Reader: r.Client, Namespace: "system", Name: "ca", Lifetime: time.Hour, RenewBefore: 30 * time.Minute}
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(anchor), anchor); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: anchor.Namespace, Name: anchor.Name + "-tls"}
	issued := func() string {
		t.Helper()
		// The API server gives every object a UID; the fake client does not.
		var sec corev1.Secret
		if err := r.ensureNodeCertificate(t.Context(), anchor, nc); err != nil {
			t.Fatal(err)
		}
		if err := r.Get(t.Context(), key, &sec); err != nil {
			t.Fatal(err)
		}
		if sec.UID == "" {
			sec.UID = "secret-uid"
			if err := r.Update(t.Context(), &sec); err != nil {
				t.Fatal(err)
			}
		}
		return string(sec.Data[corev1.TLSCertKey])
	}
	first := issued()
	if issued() != first {
		t.Fatal("a fresh certificate was replaced")
	}
	// Half of the lifetime later, as seen by a longer renewal time.
	r.InstallCertificates.RenewBefore = time.Hour
	if issued() == first {
		t.Fatal("a certificate that ends soon was kept")
	}
}
