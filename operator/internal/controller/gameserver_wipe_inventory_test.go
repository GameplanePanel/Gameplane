package controller

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/util/cert"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestGameServerReconcileInventoriesWipeWorkersOnce(t *testing.T) {
	s := wipeScheme(t)
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	gs := wipeGameServer(false, "")
	gs.Spec.TemplateRollout = &gameplanev1alpha1.TemplateRolloutSpec{Policy: "OnRequest"}
	tmpl := &gameplanev1alpha1.GameTemplate{ObjectMeta: metav1.ObjectMeta{Name: gs.Spec.TemplateRef.Name}, Spec: gameplanev1alpha1.GameTemplateSpec{Image: "example.invalid/game:unit"}}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := cert.NewSelfSignedCACert(cert.Config{CommonName: "wipe-inventory-test"}, key)
	if err != nil {
		t.Fatal(err)
	}
	caSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "agent-ca", Namespace: gs.Namespace}, Data: map[string][]byte{
		"ca.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}),
		"ca.key": pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
	}}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs, tmpl, caSecret).WithStatusSubresource(gs).Build()
	reader := &wipeInventoryReader{Reader: c, sentinelNamespace: gs.Namespace, sentinelServer: gs.Name}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s, AgentCASecretName: caSecret.Name, AgentCASecretNamespace: caSecret.Namespace}
	// This test measures an ordinary already-admitted reconcile. Template
	// admission has its own live worker checks and transition tests.
	revision, err := r.saveTemplateSnapshot(t.Context(), gs, tmpl)
	if err != nil {
		t.Fatal(err)
	}
	if gs.Annotations == nil {
		gs.Annotations = map[string]string{}
	}
	gs.Annotations[effectiveTemplateAnnotation] = revision
	if err := c.Update(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	if err := r.reportTemplateRevision(t.Context(), gs, revision, lifecycleOperation{}, false); err != nil {
		t.Fatal(err)
	}
	// Exercise both initial child/status creation and the next full pass. Idle
	// and capture reconciliation participate, rather than just lifecycle helpers.
	for pass := range 2 {
		if pass == 1 {
			// An invalid unadmitted catalog revision must not revoke exposure
			// or block rendering from the existing valid effective snapshot.
			tmpl.Spec.SentinelIsolation = true
			if err := c.Update(t.Context(), tmpl); err != nil {
				t.Fatal(err)
			}
			isolated := tmpl.DeepCopy()
			isolated.Spec.SentinelIsolation = true
			isolated.Spec.Ports = []gameplanev1alpha1.GamePort{{Name: "game", ContainerPort: 25565, Advertise: true}}
			if err := r.reconcileSentinelIsolation(t.Context(), gs, isolated); err != nil {
				t.Fatal(err)
			}
			// Measure a settled revision observation, as in the first pass.
			// A status transition during reconcile changes ResourceVersion and
			// correctly requires a fresh worker inventory before mutation.
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(gs), gs); err != nil {
				t.Fatal(err)
			}
			_, desired, err := templateSnapshot(tmpl)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.reportTemplateRevision(t.Context(), gs, desired, lifecycleOperation{}, false); err != nil {
				t.Fatal(err)
			}
		}
		reader.jobGets, reader.podLists, reader.filteredPodLists, reader.sentinelPodLists = 0, 0, 0, 0
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gs)}); err != nil {
			t.Fatal(err)
		}
		var workload appsv1.StatefulSet
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(gs), &workload); err != nil {
			t.Fatal(err)
		}
		if workload.Spec.Replicas == nil || *workload.Spec.Replicas != 1 {
			t.Fatal("ordinary reconcile did not produce a running workload")
		}
		// Only the first pass searches the whole namespace for legacy workers.
		// The next one lists this server's labeled workers once instead.
		if reader.jobGets != 1 || reader.podLists != 1-pass {
			t.Fatalf("full reconcile pass %d repeated its uncached worker inventory: Job GETs=%d Pod LISTs=%d", pass, reader.jobGets, reader.podLists)
		}
		if reader.filteredPodLists != 2*pass || reader.sentinelPodLists != pass {
			t.Fatalf("unexpected filtered inventories: all=%d want=%d sentinel=%d want=%d", reader.filteredPodLists, 2*pass, reader.sentinelPodLists, pass)
		}
	}
}

func TestWipeInventoryCannotAuthorizeRecreatedWorkload(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	var workers wipeWorkerState
	if changed, err := r.ensureWipeGuard(t.Context(), gs, &workers); err != nil || changed {
		t.Fatalf("preflight: changed=%t err=%v", changed, err)
	}
	if err := c.Delete(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	replacement := gs.DeepCopy()
	replacement.UID, replacement.ResourceVersion = "replacement", ""
	if err := c.Create(t.Context(), replacement); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileStatefulSet(t.Context(), gs, &gameplanev1alpha1.GameTemplate{}, nil, &materializedConfig{}, 1, &workers); err == nil {
		t.Fatal("old inventory authorized a replacement GameServer's workload")
	}
	var workload appsv1.StatefulSet
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(gs), &workload); !apierrors.IsNotFound(err) {
		t.Fatalf("stale callback created workload: %v", err)
	}
}

type wipeInventoryReader struct {
	client.Reader
	jobGets, podLists                  int
	filteredPodLists, sentinelPodLists int
	sentinelNamespace, sentinelServer  string
}

func (r *wipeInventoryReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*batchv1.Job); ok {
		r.jobGets++
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

func (r *wipeInventoryReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*corev1.PodList); ok {
		options := (&client.ListOptions{}).ApplyOptions(opts)
		// Wipe inventory deliberately reads every Pod in the namespace so
		// unlabeled legacy workers remain visible. Filtered safety queries,
		// such as sentinel opt-out drainage, are separate inventories.
		if (options.LabelSelector == nil || options.LabelSelector.Empty()) &&
			(options.FieldSelector == nil || options.FieldSelector.Empty()) {
			r.podLists++
		} else {
			r.filteredPodLists++
			expected := labels.SelectorFromSet(labels.Set{"app.kubernetes.io/instance": r.sentinelServer, sentinelIsolationLabel: "true"})
			if r.sentinelServer != "" && options.Namespace == r.sentinelNamespace && options.LabelSelector != nil && options.LabelSelector.String() == expected.String() && (options.FieldSelector == nil || options.FieldSelector.Empty()) {
				r.sentinelPodLists++
			}
		}
	}
	return r.Reader.List(ctx, list, opts...)
}

func TestWipeInventoryReaderSeparatesFilteredPodQueries(t *testing.T) {
	reader := &wipeInventoryReader{Reader: fake.NewClientBuilder().WithScheme(wipeScheme(t)).Build(), sentinelNamespace: "games", sentinelServer: "server"}
	for range 2 {
		var pods corev1.PodList
		if err := reader.List(t.Context(), &pods, client.InNamespace("games")); err != nil {
			t.Fatal(err)
		}
		if err := reader.List(t.Context(), &pods, client.InNamespace("games"), client.MatchingLabels{
			"app.kubernetes.io/instance": "server", sentinelIsolationLabel: "true",
		}); err != nil {
			t.Fatal(err)
		}
		if err := reader.List(t.Context(), &pods, client.InNamespace("games"), client.MatchingLabels{wipeUIDLabel: "extra-wipe-query"}); err != nil {
			t.Fatal(err)
		}
	}
	if reader.podLists != 2 {
		t.Fatalf("duplicate unfiltered inventories must count independently of sentinel queries: got %d", reader.podLists)
	}
	if reader.filteredPodLists != 4 || reader.sentinelPodLists != 2 {
		t.Fatalf("filtered inventories were hidden or misclassified: all=%d sentinel=%d", reader.filteredPodLists, reader.sentinelPodLists)
	}
}

func TestWipeInventoryIsSharedWithWorkloadMutation(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	var workers wipeWorkerState
	if changed, err := r.ensureWipeGuard(t.Context(), gs, &workers); err != nil || changed {
		t.Fatalf("preflight: changed=%t err=%v", changed, err)
	}
	if err := r.reconcileStatefulSet(t.Context(), gs, &gameplanev1alpha1.GameTemplate{}, nil, &materializedConfig{}, 1, &workers); err != nil {
		t.Fatal(err)
	}
	if reader.jobGets != 1 || reader.podLists != 1 || reader.filteredPodLists != 0 {
		t.Fatalf("ordinary reconcile inventoried workers repeatedly: Job GETs=%d Pod LISTs=%d filtered=%d", reader.jobGets, reader.podLists, reader.filteredPodLists)
	}
}

func TestWipeInventoryRechecksChangedServerBeforeWorkloadMutation(t *testing.T) {
	for _, guarded := range []bool{false, true} {
		t.Run(map[bool]string{false: "released guard with orphan", true: "concurrent wipe guard"}[guarded], func(t *testing.T) {
			s := wipeScheme(t)
			gs := wipeGameServer(false, "")
			c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
			reader := &wipeInventoryReader{Reader: c}
			r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
			var workers wipeWorkerState
			if changed, err := r.ensureWipeGuard(t.Context(), gs, &workers); err != nil || changed {
				t.Fatalf("preflight: changed=%t err=%v", changed, err)
			}
			current := gs.DeepCopy()
			current.Annotations["test/concurrent-update"] = "new-version"
			if guarded {
				current.Annotations[WipeRequestedAnnotation] = "new-wipe"
				current.Annotations[wipeGuardAnnotation] = "new-wipe"
			}
			if err := c.Update(t.Context(), current); err != nil {
				t.Fatal(err)
			}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "orphan", Namespace: gs.Namespace, Labels: map[string]string{wipeUIDLabel: string(gs.UID)}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
			if err := c.Create(t.Context(), pod); err != nil {
				t.Fatal(err)
			}
			if err := r.reconcileStatefulSet(t.Context(), gs, &gameplanev1alpha1.GameTemplate{}, nil, &materializedConfig{}, 1, &workers); err != nil {
				t.Fatal(err)
			}
			var workload appsv1.StatefulSet
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(gs), &workload); err != nil {
				t.Fatal(err)
			}
			if workload.Spec.Replicas == nil || *workload.Spec.Replicas != 0 {
				t.Fatal("cached empty inventory allowed a concurrent wipe to start the workload")
			}
			// The recheck after the first inventory lists labeled workers only.
			wantFiltered := 1
			if guarded {
				wantFiltered = 0
			}
			if reader.podLists != 1 || reader.filteredPodLists != wantFiltered {
				t.Fatalf("Pod LISTs=%d filtered=%d want 1 unfiltered and %d filtered", reader.podLists, reader.filteredPodLists, wantFiltered)
			}
		})
	}
}

func TestWipeReconcileReusesOwnedJobInventory(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(true, "active")
	gs.Annotations[wipeGuardAnnotation] = "active"
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-wipe", Namespace: gs.Namespace, UID: "worker", Labels: map[string]string{wipeTokenLabel: "active"}}, Status: batchv1.JobStatus{Active: 1}}
	if err := controllerutil.SetControllerReference(gs, job, s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs, job).Build()
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	var workers wipeWorkerState
	if changed, err := r.ensureWipeGuard(t.Context(), gs, &workers); err != nil || changed {
		t.Fatalf("preflight: changed=%t err=%v", changed, err)
	}
	if err := r.reconcileWipe(t.Context(), gs, &gameplanev1alpha1.GameTemplate{}, &workers); err != nil {
		t.Fatal(err)
	}
	if reader.jobGets != 1 || reader.podLists != 1 || reader.filteredPodLists != 0 {
		t.Fatalf("active wipe repeated its worker reads: Job GETs=%d Pod LISTs=%d filtered=%d", reader.jobGets, reader.podLists, reader.filteredPodLists)
	}
}
