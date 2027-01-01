package controller

import (
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
)

// An upgrade must not replace a running game Pod whose agent image stays the
// same: it takes the new parts of the Pod at its next start.
func TestRunningPodOfAnOlderReleaseKeepsItsTemplate(t *testing.T) {
	r, gs, effective := revisionFixture(t)
	r.AgentImage = "agent:pinned"
	key := client.ObjectKeyFromObject(gs)
	apply := func(replicas int32) corev1.PodSpec {
		t.Helper()
		if err := r.reconcileStatefulSet(t.Context(), gs, effective, nil, &materializedConfig{}, replicas); err != nil {
			t.Fatal(err)
		}
		var ss appsv1.StatefulSet
		if err := r.Get(t.Context(), key, &ss); err != nil {
			t.Fatal(err)
		}
		return ss.Spec.Template.Spec
	}
	apply(1)

	// The older release named the metrics port differently.
	var ss appsv1.StatefulSet
	if err := r.Get(t.Context(), key, &ss); err != nil {
		t.Fatal(err)
	}
	keepAgentPorts(ss.Spec.Template.Spec.Containers, []corev1.Container{{
		Name: "agent", Ports: []corev1.ContainerPort{{Name: "agent", ContainerPort: 8090}, {Name: "metrics", ContainerPort: 9090}},
	}})
	if err := r.Update(t.Context(), &ss); err != nil {
		t.Fatal(err)
	}
	old := ss.Spec.Template.Spec
	r.InstallCertificates = &InstallCertificates{}
	if got := apply(1); !apiequality.Semantic.DeepEqual(got, old) {
		t.Fatalf("the Pod of a running server changed, which restarts it:\n%+v\nwant\n%+v", got, old)
	}
	if got := apply(0); !apiequality.Semantic.DeepEqual(got, old) {
		t.Fatalf("a stopped server changed before its next start:\n%+v\nwant\n%+v", got, old)
	}
	for _, when := range []string{"at the next start", "while it runs"} {
		got := apply(1)
		agent := slices.IndexFunc(got.Containers, func(c corev1.Container) bool { return c.Name == "agent" })
		if predatesInstallCA(&got, "agent:pinned") || got.Containers[agent].Ports[1].Name != metricsTLSPort {
			t.Fatalf("%s: the Pod lacks the new volume or port: %+v", when, got)
		}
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

// A server that is refused before its children are reconciled must not hold up
// a replacement of the CA for the whole install.
func TestRefusedServerFollowsTheInstallCA(t *testing.T) {
	r, gs := moveReconciler(t, &askedAgent{})
	if err := r.reconcileServerCertificates(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileTunnelCertificate(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	names := []string{"srv-agent-tls", "srv-capture-tls", "srv-tunnel-tls"}
	before := map[string]string{}
	for _, name := range names {
		before[name] = serverSecret(t, r, name).ResourceVersion
	}
	if err := r.followInstallCA(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if serverSecret(t, r, name).ResourceVersion != before[name] {
			t.Errorf("%s was written although it is current", name)
		}
	}

	ca, certPEM, keyPEM, err := pki.NewCA("gameplane-ca", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	authority := serverSecret(t, r, "gameplane-ca")
	authority.Data = map[string][]byte{"ca.crt": certPEM, "ca.key": keyPEM}
	if err := r.Update(t.Context(), authority); err != nil {
		t.Fatal(err)
	}
	// The template does not exist, so the pass ends before any child.
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), gs); err != nil {
		t.Fatal(err)
	}
	gs.Spec.TemplateRef.Name = "absent"
	if err := r.Update(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	_, reconcileErr := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gs)})
	for i, role := range []pki.Role{pki.RoleAgent, pki.RoleCapture, pki.RoleTunnel} {
		sec := serverSecret(t, r, names[i])
		assertInstallCertificate(t, sec, role)
		if sec.Annotations[caFingerprintAnnotation] != ca.Fingerprint() {
			t.Errorf("%s stays on the old CA (the pass ended with %v)", names[i], reconcileErr)
		}
	}
}

func TestFollowInstallCACreatesNothing(t *testing.T) {
	r, gs := moveReconciler(t, &askedAgent{})
	if err := r.followInstallCA(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	var secrets corev1.SecretList
	if err := r.List(t.Context(), &secrets, client.InNamespace("ns")); err != nil {
		t.Fatal(err)
	}
	for _, sec := range secrets.Items {
		if sec.Name != "agent-ca" && sec.Name != "gameplane-ca" {
			t.Errorf("made %s", sec.Name)
		}
	}
}
