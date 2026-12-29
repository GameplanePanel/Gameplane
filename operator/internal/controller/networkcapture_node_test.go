package controller

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestNodeCaptureWorkerBoundAndNoCredentials(t *testing.T) {
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap-test", UID: "capture-uid"}}
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "server-uid"}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{UID: "11111111-2222-3333-4444-555555555555"}, Spec: corev1.PodSpec{NodeName: "target-node"}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "game", ContainerID: "containerd://" + strings.Repeat("a", 64), State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}
	spec, err := nodeWorkerPodSpec(nc, gs, pod, "image", corev1.PullAlways, "pvc", "tcp port 25565", 10, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Containers[0].ImagePullPolicy != corev1.PullAlways {
		t.Errorf("worker pull policy = %q", spec.Containers[0].ImagePullPolicy)
	}
	if !spec.HostPID || spec.HostNetwork || spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken || spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Fatalf("unsafe worker isolation: %+v", spec)
	}
	if len(spec.Volumes) != 1 || spec.Volumes[0].PersistentVolumeClaim == nil {
		t.Fatalf("worker acquired host paths or credentials: %+v", spec.Volumes)
	}
	if len(spec.Containers) != 1 || *spec.Containers[0].SecurityContext.RunAsUser != 0 || *spec.Containers[0].SecurityContext.AllowPrivilegeEscalation {
		t.Fatalf("unexpected worker privileges: %+v", spec.Containers)
	}
	node := spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchFields[0]
	if node.Key != "metadata.name" || len(node.Values) != 1 || node.Values[0] != "target-node" {
		t.Fatalf("worker not bound to exact node: %+v", node)
	}
	pod.Spec.HostNetwork = true
	if _, err := nodeWorkerPodSpec(nc, gs, pod, "image", "", "pvc", "tcp port 25565", 10, 1024); err == nil {
		t.Fatal("host network target accepted")
	}
	pod.Spec.HostNetwork = false
	pod.Status.ContainerStatuses[0].ContainerID = "docker://" + strings.Repeat("a", 64)
	if _, err := nodeWorkerPodSpec(nc, gs, pod, "image", "", "pvc", "tcp port 25565", 10, 1024); err == nil {
		t.Fatal("unsupported runtime accepted")
	}
}

// diagnosticsIn is the node diagnostics add-on set up in namespace.
func diagnosticsIn(namespace string) func() NodeDiagnostics {
	return func() NodeDiagnostics { return NodeDiagnostics{Namespace: namespace} }
}

func nodeReconcilerFixture(t *testing.T, objects ...client.Object) *NetworkCaptureReconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, batchv1.AddToScheme, gameplanev1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&gameplanev1alpha1.NetworkCapture{}, &gameplanev1alpha1.GameServer{}).WithObjects(objects...).Build()
	return &NetworkCaptureReconciler{Client: c, APIReader: c, Scheme: scheme, CaptureEnabled: true, RestrictedWorkloads: true, NodeDiagnostics: diagnosticsIn("diagnostics"), ProtectedNamespaces: []string{"games", "system"}}
}

func TestNodeCaptureRejectsEveryProtectedNamespace(t *testing.T) {
	for _, namespace := range []string{"games-other", "control", "certificates", "modules", "operator-pod"} {
		t.Run(namespace, func(t *testing.T) {
			nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: namespace}}, Status: gameplanev1alpha1.NetworkCaptureStatus{Phase: gameplanev1alpha1.CapturePhaseRunning}}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace, Labels: map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}}}
			r := nodeReconcilerFixture(t, nc, ns)
			r.NodeDiagnostics = diagnosticsIn(namespace)
			r.AgentCASecretNamespace = "certificates"
			r.ProtectedNamespaces = []string{"games", "games-other", "control", "certificates", "modules", "operator-pod"}
			if _, err := r.reconcileNodeCapture(t.Context(), nc); err != nil {
				t.Fatal(err)
			}
			if nc.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || !strings.Contains(nc.Status.Message, "separate") {
				t.Fatalf("protected namespace accepted: %+v", nc.Status)
			}
			var anchors corev1.ConfigMapList
			if err := r.List(t.Context(), &anchors); err != nil || len(anchors.Items) != 0 {
				t.Fatalf("protected namespace acquired artifacts: %v %+v", err, anchors)
			}
		})
	}
}

func TestNodeCaptureRejectsMissingOrUnboundedNamespaceScope(t *testing.T) {
	for _, protected := range [][]string{nil, {}, {""}, {"games", "*"}, {"games", ""}, {"games,other"}} {
		nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture-uid"}}
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "diagnostics", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}}}
		r := nodeReconcilerFixture(t, nc, ns)
		r.ProtectedNamespaces = protected
		if failure, err := r.validateNodeCaptureNamespace(t.Context(), nc); err != nil || !strings.Contains(failure, "explicit") {
			t.Fatalf("namespace scope %q did not fail closed: %q %v", protected, failure, err)
		}
	}
}

func TestNodeCaptureNamespaceScopeChangeDrainsWorkers(t *testing.T) {
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"}}, Status: gameplanev1alpha1.NetworkCaptureStatus{Phase: gameplanev1alpha1.CapturePhaseRunning}}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "diagnostics", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}}}
	worker := diagnosticTestPod(t, nc)
	r := nodeReconcilerFixture(t, nc, ns, worker)
	if failure, err := r.validateNodeCaptureNamespace(t.Context(), nc); err != nil || failure != "" {
		t.Fatalf("separate diagnostics namespace rejected: %q %v", failure, err)
	}
	r.ProtectedNamespaces = append(r.ProtectedNamespaces, "diagnostics")
	if result, err := r.reconcileNodeCapture(t.Context(), nc); err != nil || result.RequeueAfter == 0 {
		t.Fatalf("changed namespace scope did not wait for worker drain: %+v %v", result, err)
	}
	if nc.Status.Phase != gameplanev1alpha1.CapturePhaseRunning {
		t.Fatal("capture failed before worker drain")
	}
	if _, err := r.reconcileNodeCapture(t.Context(), nc); err != nil {
		t.Fatal(err)
	}
	if nc.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || !strings.Contains(nc.Status.Message, "separate") {
		t.Fatalf("changed namespace scope did not revoke capture: %+v", nc.Status)
	}
}

func TestNodeCaptureValidatesNamespaceOnEveryReconcile(t *testing.T) {
	for _, test := range []struct {
		name, configured, recorded, enforcement, controlPlane, want string
	}{
		{"prefilled-foreign", "diagnostics", "foreign", "privileged", "system", "configured diagnostics namespace"},
		{"same-as-games", "games", "games", "privileged", "system", "separate"},
		{"same-as-control-plane", "system", "system", "privileged", "system", "separate"},
		{"psa-revoked", "diagnostics", "diagnostics", "restricted", "system", "explicitly permit privileged"},
		{"psa-omitted", "diagnostics", "diagnostics", "", "system", "explicitly permit privileged"},
	} {
		t.Run(test.name, func(t *testing.T) {
			nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: test.recorded}}, Status: gameplanev1alpha1.NetworkCaptureStatus{Phase: gameplanev1alpha1.CapturePhaseRunning}}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: test.configured, Labels: map[string]string{"pod-security.kubernetes.io/enforce": test.enforcement}}}
			r := nodeReconcilerFixture(t, nc, ns)
			r.NodeDiagnostics = diagnosticsIn(test.configured)
			r.AgentCASecretNamespace = test.controlPlane
			if _, err := r.reconcileNodeCapture(t.Context(), nc); err != nil {
				t.Fatal(err)
			}
			var live gameplanev1alpha1.NetworkCapture
			if err := r.Get(t.Context(), client.ObjectKeyFromObject(nc), &live); err != nil {
				t.Fatal(err)
			}
			if live.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || !strings.Contains(live.Status.Message, test.want) {
				t.Fatalf("namespace authorization bypassed: %+v", live.Status)
			}
			var anchors corev1.ConfigMapList
			if err := r.List(t.Context(), &anchors); err != nil || len(anchors.Items) != 0 {
				t.Fatalf("invalid namespace acquired artifacts: %v %+v", err, anchors)
			}
		})
	}
}

func TestNodeCaptureNamespaceRevocationDrainsBeforeFailure(t *testing.T) {
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"}}, Status: gameplanev1alpha1.NetworkCaptureStatus{Phase: gameplanev1alpha1.CapturePhaseRunning}}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "diagnostics", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "restricted"}}}
	worker := diagnosticTestPod(t, nc)
	r := nodeReconcilerFixture(t, nc, ns, worker)
	if result, err := r.reconcileNodeCapture(t.Context(), nc); err != nil || result.RequeueAfter == 0 {
		t.Fatalf("revocation did not wait for worker drain: %+v %v", result, err)
	}
	if nc.Status.Phase != gameplanev1alpha1.CapturePhaseRunning {
		t.Fatal("failure published before worker drain")
	}
	if _, err := r.reconcileNodeCapture(t.Context(), nc); err != nil {
		t.Fatal(err)
	}
	if nc.Status.Phase != gameplanev1alpha1.CapturePhaseFailed {
		t.Fatalf("revocation not reported: %+v", nc.Status)
	}
}

func TestNodeCaptureRevokedNamespacePreservesTerminalRetention(t *testing.T) {
	completed := metav1.NewTime(time.Now().Add(-time.Minute))
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"}}, Status: gameplanev1alpha1.NetworkCaptureStatus{Phase: gameplanev1alpha1.CapturePhaseFailed, CompletionTime: &completed}}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "diagnostics", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "restricted"}}}
	anchor := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: nodeCaptureName(nc), Namespace: ns.Name, Labels: map[string]string{nodeCaptureUIDLabel: string(nc.UID)}}}
	r := nodeReconcilerFixture(t, nc, ns, anchor)
	if result, err := r.reconcileNodeCapture(t.Context(), nc); err != nil || result.RequeueAfter == 0 {
		t.Fatalf("revocation interrupted terminal retention: %+v %v", result, err)
	}
	if !nc.Status.CompletionTime.Equal(&completed) {
		t.Fatal("revocation restarted the retention clock")
	}
	var secrets corev1.SecretList
	if err := r.List(t.Context(), &secrets); err != nil || len(secrets.Items) != 0 {
		t.Fatalf("revoked namespace received certificate writes: %v %+v", err, secrets)
	}
}

type staleCaptureListClient struct{ client.Client }

func (c staleCaptureListClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if captures, ok := list.(*gameplanev1alpha1.NetworkCaptureList); ok {
		captures.Items = nil
		return nil
	}
	return c.Client.List(ctx, list, opts...)
}

func TestQueuedCaptureKeepsAuthorizedServerUID(t *testing.T) {
	for _, backend := range []string{"server", "node"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "replacement"}}
			// The API sets an owner UID without marking the GameServer as controller.
			owner := metav1.OwnerReference{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: gs.Name, UID: "original"}
			nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "capture", Namespace: gs.Namespace, UID: "capture",
				OwnerReferences: []metav1.OwnerReference{owner}, Annotations: map[string]string{captureBackendAnnotation: backend}}}
			nc.Spec.ServerRef.Name = gs.Name
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "diagnostics", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}}}
			r := nodeReconcilerFixture(t, gs, nc, ns)
			r.RestrictedWorkloads = backend == "node"
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(nc)}); err != nil {
				t.Fatal(err)
			}
			if err := r.Get(ctx, client.ObjectKeyFromObject(nc), nc); err != nil {
				t.Fatal(err)
			}
			if nc.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || nc.Status.Message != "target GameServer identity changed" || captureOwnerUID(nc.OwnerReferences, gs.Name) != "original" {
				t.Fatalf("capture followed a replacement: status=%+v owners=%v", nc.Status, nc.OwnerReferences)
			}
			if err := r.Get(ctx, client.ObjectKeyFromObject(gs), gs); err != nil || gs.Status.Capture != nil {
				t.Fatalf("replacement server status: %+v, error: %v", gs.Status.Capture, err)
			}
		})
	}
}

func TestCaptureInjectionRejectsReplacementServerPod(t *testing.T) {
	for _, path := range []string{"queued capture", "eager injection"} {
		t.Run(path, func(t *testing.T) {
			ctx := t.Context()
			gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "original"},
				Spec: gameplanev1alpha1.GameServerSpec{Capture: &gameplanev1alpha1.CaptureConfiguration{Enabled: true}}}
			// Model the old GameServer read followed by its replacement's workload reads.
			replacement := gs.DeepCopy()
			replacement.UID = "replacement"
			serverKind := gameplanev1alpha1.GroupVersion.WithKind("GameServer")
			ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: gs.Name, Namespace: gs.Namespace, UID: "replacement-set",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(replacement, serverKind)}}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-0", Namespace: gs.Namespace, UID: "replacement-pod",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}}}
			nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "capture", Namespace: gs.Namespace, UID: "capture",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, serverKind)}}}
			nc.Spec.ServerRef.Name = gs.Name
			injections := 0
			c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(gs, nc, ss, pod).WithStatusSubresource(gs, nc).
				WithInterceptorFuncs(interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, subresource string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if subresource == "ephemeralcontainers" {
						injections++
						return nil
					}
					return c.SubResource(subresource).Update(ctx, obj, opts...)
				}}).Build()
			if path == "eager injection" {
				r := &GameServerReconciler{Client: c, APIReader: c, CaptureEnabled: true}
				if err := r.reconcileCapture(ctx, gs); err != nil {
					t.Fatal(err)
				}
			} else {
				sidecar := &stopRecordingSidecar{known: true}
				r := &NetworkCaptureReconciler{Client: c, APIReader: c, Scheme: c.Scheme(), SidecarClient: sidecar, CaptureEnabled: true,
					CaptureDefaultMaxDurationSeconds: 60, CaptureDefaultMaxSizeBytes: 1024}
				if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(nc)}); err != nil {
					t.Fatal(err)
				}
				if err := c.Get(ctx, client.ObjectKeyFromObject(nc), nc); err != nil {
					t.Fatal(err)
				}
				if nc.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || nc.Status.Message != "target Pod is not controlled by this GameServer" || sidecar.statusCalls != 0 {
					t.Fatalf("capture reached replacement Pod: status=%+v sidecar checks=%d", nc.Status, sidecar.statusCalls)
				}
			}
			if injections != 0 {
				t.Fatalf("attempted %d injections into the replacement Pod", injections)
			}
		})
	}
}

func TestServerCaptureRechecksPodBackendBeforeStart(t *testing.T) {
	ctx := t.Context()
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "server"},
		Spec: gameplanev1alpha1.GameServerSpec{Capture: &gameplanev1alpha1.CaptureConfiguration{Enabled: true}}}
	owner := *metav1.NewControllerRef(gs, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: gs.Name, Namespace: gs.Namespace, UID: "set", OwnerReferences: []metav1.OwnerReference{owner}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-0", Namespace: gs.Namespace, UID: "pod",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
		Spec: corev1.PodSpec{EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: captureContainerName}}}}}
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "capture", Namespace: gs.Namespace, UID: "capture",
		OwnerReferences: []metav1.OwnerReference{owner}, Annotations: map[string]string{captureBackendAnnotation: "server"}}}
	nc.Spec.ServerRef.Name = gs.Name
	podReads := 0
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(gs, nc, ss, pod).WithStatusSubresource(gs, nc).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := c.Get(ctx, key, obj, opts...); err != nil {
				return err
			}
			if current, ok := obj.(*corev1.Pod); ok {
				podReads++
				if podReads == 2 {
					current.Annotations = map[string]string{workloadSecurityLabel: "restricted"}
				}
			}
			return nil
		}}).Build()
	sidecar := &stopRecordingSidecar{known: true}
	r := &NetworkCaptureReconciler{Client: c, APIReader: c, SidecarClient: sidecar, CaptureEnabled: true,
		CaptureDefaultMaxDurationSeconds: 60, CaptureDefaultMaxSizeBytes: 1024}
	key := client.ObjectKeyFromObject(nc)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, nc); err != nil {
		t.Fatal(err)
	}
	if podReads != 2 || nc.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || nc.Status.Message != "capture backend changed after authorization" || sidecar.statusCalls != 0 {
		t.Fatalf("capture reached changed backend: Pod reads=%d status=%+v sidecar checks=%d", podReads, nc.Status, sidecar.statusCalls)
	}
}

func TestNodeCaptureExclusivityUsesLiveList(t *testing.T) {
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "server"}, Spec: gameplanev1alpha1.GameServerSpec{Capture: &gameplanev1alpha1.CaptureConfiguration{Enabled: true, NodeDiagnostic: true}}}
	owner := metav1.OwnerReference{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: gs.Name, UID: gs.UID, Controller: ptrTo(true)}
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "newer", Namespace: "games", UID: "newer", CreationTimestamp: metav1.NewTime(time.Now()), OwnerReferences: []metav1.OwnerReference{owner}}}
	nc.Spec.ServerRef.Name = gs.Name
	older := nc.DeepCopy()
	older.Name = "older"
	older.UID = "older"
	older.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Minute))
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: gs.Name, Namespace: gs.Namespace, UID: "statefulset", OwnerReferences: []metav1.OwnerReference{owner}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "game-0", Namespace: "games", UID: "pod", OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: ss.Name, UID: ss.UID, Controller: ptrTo(true)}}}, Spec: corev1.PodSpec{NodeName: "node"}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "game", ContainerID: "containerd://" + strings.Repeat("a", 64), State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "diagnostics", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}}}
	r := nodeReconcilerFixture(t, gs, nc, older, ss, pod, ns)
	r.Client = staleCaptureListClient{r.Client}
	if _, err := r.reconcileNodeCapture(t.Context(), nc); err != nil {
		t.Fatal(err)
	}
	var live gameplanev1alpha1.NetworkCapture
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(nc), &live); err != nil {
		t.Fatal(err)
	}
	if live.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || !strings.Contains(live.Status.Message, "another capture") {
		t.Fatalf("stale cache bypassed exclusivity: %+v", live.Status)
	}
	if live.Annotations[nodeCaptureNamespaceAnnotation] != "" {
		t.Fatal("new worker bound despite older request")
	}
}

// The add-on's record moves to a namespace without the privileged label after
// the first check of a reconcile: the capture must not be bound to it.
func TestNodeCaptureBindsOnlyACheckedNamespace(t *testing.T) {
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "server"}, Spec: gameplanev1alpha1.GameServerSpec{Capture: &gameplanev1alpha1.CaptureConfiguration{Enabled: true, NodeDiagnostic: true}}}
	owner := metav1.OwnerReference{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: gs.Name, UID: gs.UID, Controller: ptrTo(true)}
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture", OwnerReferences: []metav1.OwnerReference{owner}}}
	nc.Spec.ServerRef.Name = gs.Name
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: gs.Name, Namespace: gs.Namespace, UID: "statefulset", OwnerReferences: []metav1.OwnerReference{owner}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "game-0", Namespace: "games", UID: "pod", OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: ss.Name, UID: ss.UID, Controller: ptrTo(true)}}}, Spec: corev1.PodSpec{NodeName: "node"}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "game", ContainerID: "containerd://" + strings.Repeat("a", 64), State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}
	checked := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "diagnostics", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}}}
	moved := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "moved"}}
	r := nodeReconcilerFixture(t, gs, nc, ss, pod, checked, moved)
	reads := 0
	r.NodeDiagnostics = func() NodeDiagnostics {
		reads++
		if reads == 1 {
			return NodeDiagnostics{Namespace: "diagnostics"}
		}
		return NodeDiagnostics{Namespace: "moved"}
	}
	if result, err := r.reconcileNodeCapture(t.Context(), nc); err != nil || result.RequeueAfter == 0 {
		t.Fatalf("reconcile = %+v, %v, want another pass", result, err)
	}
	var live gameplanev1alpha1.NetworkCapture
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(nc), &live); err != nil {
		t.Fatal(err)
	}
	if bound := live.Annotations[nodeCaptureNamespaceAnnotation]; bound != "" {
		t.Fatalf("capture bound to %q, which was not checked", bound)
	}
	var anchors corev1.ConfigMapList
	if err := r.List(t.Context(), &anchors); err != nil || len(anchors.Items) != 0 {
		t.Fatalf("artifacts in an unchecked namespace: %v %+v", err, anchors)
	}
	if _, err := r.reconcileNodeCapture(t.Context(), &live); err != nil {
		t.Fatal(err)
	}
	if live.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || !strings.Contains(live.Status.Message, "privileged") {
		t.Fatalf("status = %+v, want the refusal of the new namespace", live.Status)
	}
}

func TestDeletingNodeCaptureReleasesOnlyItsOwnLock(t *testing.T) {
	for _, test := range []struct {
		name, active, serverUID string
		clear                   bool
	}{{"matching", "cap", "server", true}, {"other-capture", "other", "server", false}, {"replaced-server", "cap", "replacement", false}} {
		t.Run(test.name, func(t *testing.T) {
			gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: types.UID(test.serverUID)}, Status: gameplanev1alpha1.GameServerStatus{Capture: &gameplanev1alpha1.CaptureStatus{ActiveCapture: ptrTo(test.active)}}}
			nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture", Finalizers: []string{nodeCaptureFinalizer}, DeletionTimestamp: ptrTo(metav1.Now()), Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "game", UID: "server", Controller: ptrTo(true)}}}}
			nc.Spec.ServerRef.Name = gs.Name
			r := nodeReconcilerFixture(t, gs, nc)
			if _, err := r.reconcileNodeCapture(t.Context(), nc); err != nil {
				t.Fatal(err)
			}
			var live gameplanev1alpha1.GameServer
			if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &live); err != nil {
				t.Fatal(err)
			}
			if (live.Status.Capture.ActiveCapture == nil) != test.clear {
				t.Fatalf("wrong lock release: %+v", live.Status.Capture)
			}
		})
	}
}

func TestNodeWorkerCopiesTargetTolerations(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{UID: "pod"}, Spec: corev1.PodSpec{NodeName: "tainted-node", Tolerations: []corev1.Toleration{{Key: "game-nodes", Operator: corev1.TolerationOpEqual, Value: "dedicated", Effect: corev1.TaintEffectNoSchedule}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "game", ContainerID: "containerd://" + strings.Repeat("a", 64), State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}
	spec, err := nodeWorkerPodSpec(&gameplanev1alpha1.NetworkCapture{}, &gameplanev1alpha1.GameServer{}, pod, "image", "", "pvc", "tcp", 10, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(spec.Tolerations, pod.Spec.Tolerations) {
		t.Fatal("worker lost target tolerations")
	}
}

func TestNodeCaptureRefusesWithoutServerOptIn(t *testing.T) {
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "server-uid"}, Spec: gameplanev1alpha1.GameServerSpec{Capture: &gameplanev1alpha1.CaptureConfiguration{Enabled: true}}}
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture-uid"}}
	nc.Spec.ServerRef.Name = gs.Name
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "diagnostics", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}}}
	r := nodeReconcilerFixture(t, gs, nc, ns)
	if _, err := r.reconcileNodeCapture(t.Context(), nc); err != nil {
		t.Fatal(err)
	}
	var live gameplanev1alpha1.NetworkCapture
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(nc), &live); err != nil {
		t.Fatal(err)
	}
	if live.Status.Phase != gameplanev1alpha1.CapturePhaseFailed || !strings.Contains(live.Status.Message, "administrator") {
		t.Fatalf("opt-in refusal missing: %+v", live.Status)
	}
	var jobs batchv1.JobList
	if err := r.List(t.Context(), &jobs); err != nil || len(jobs.Items) != 0 {
		t.Fatalf("unauthorized worker: %v %+v", err, jobs)
	}
}

func diagnosticTestPod(t *testing.T, nc *gameplanev1alpha1.NetworkCapture) *corev1.Pod {
	t.Helper()
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{UID: "server"}}
	game := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{UID: "game-pod"}, Spec: corev1.PodSpec{NodeName: "node"}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "game", ContainerID: "containerd://" + strings.Repeat("a", 64), State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}
	spec, err := nodeWorkerPodSpec(nc, gs, game, "image", "", nodeCaptureName(nc), "tcp", 10, 1024)
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "worker", Namespace: nc.Annotations[nodeCaptureNamespaceAnnotation], Labels: map[string]string{nodeCaptureUIDLabel: string(nc.UID), nodeCaptureComponentLabel: "worker"}}, Spec: spec}
}

func TestDiagnosticArtifactsRequireTheLiveAnchor(t *testing.T) {
	ctx := t.Context()
	for _, state := range []string{"owned", "orphan", "shared", "old-anchor", "unlabelled"} {
		t.Run(state, func(t *testing.T) {
			nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"}}}
			anchor := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: nodeCaptureName(nc), Namespace: "diagnostics", UID: "anchor", Labels: map[string]string{nodeCaptureUIDLabel: string(nc.UID)}}}
			svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: anchor.Name + "-agent", Namespace: anchor.Namespace, UID: "service", Labels: anchor.Labels, OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(anchor, corev1.SchemeGroupVersion.WithKind("ConfigMap"))}}}
			switch state {
			case "orphan":
				svc.OwnerReferences = nil
			case "shared":
				svc.OwnerReferences = append(svc.OwnerReferences, metav1.OwnerReference{UID: "other"})
			case "old-anchor":
				svc.OwnerReferences[0].UID = "old-anchor"
			case "unlabelled":
				svc.Labels = nil
			}
			r := nodeReconcilerFixture(t, anchor, svc)
			if err := r.Get(ctx, client.ObjectKeyFromObject(anchor), anchor); err != nil {
				t.Fatal(err)
			}
			requested := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: svc.Name}}
			if err := r.createNodeObject(ctx, requested, anchor, nc); (err == nil) != (state == "owned") {
				t.Fatalf("diagnostic reuse: %v", err)
			}
		})
	}
}

func TestNodeCaptureLabelsDoNotAuthorizeOrphanDeletion(t *testing.T) {
	for _, state := range []string{"label-only", "other-capture", "shared"} {
		t.Run(state, func(t *testing.T) {
			nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"}}}
			pod := diagnosticTestPod(t, nc)
			switch state {
			case "label-only":
				pod.Spec = corev1.PodSpec{}
			case "other-capture":
				pod.Spec.Containers[0].Env[0].Value = strings.ReplaceAll(pod.Spec.Containers[0].Env[0].Value, "capture-uid", "other-uid")
			case "shared":
				pod.OwnerReferences = []metav1.OwnerReference{{UID: "other"}}
			}
			r := nodeReconcilerFixture(t, nc, pod)
			if clean, err := r.deleteNodeWorkers(t.Context(), nc); clean || err == nil {
				t.Fatalf("trusted an unrelated worker: %v", err)
			}
			if err := r.Get(t.Context(), client.ObjectKeyFromObject(pod), &corev1.Pod{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNodeCaptureDrainsOrphanWorkersBeforeCleanup(t *testing.T) {
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", Namespace: "games", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"}}}
	labels := map[string]string{nodeCaptureUIDLabel: string(nc.UID), nodeCaptureComponentLabel: "worker"}
	anchor := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: nodeCaptureName(nc), Namespace: "diagnostics", UID: "anchor", Labels: labels}}
	worker := diagnosticTestPod(t, nc)
	other := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "other-worker", Namespace: "diagnostics", UID: "other", Labels: map[string]string{nodeCaptureUIDLabel: "other", nodeCaptureComponentLabel: "worker"}}}
	r := nodeReconcilerFixture(t, nc, anchor, worker, other)
	ctx := context.Background()
	if clean, err := r.cleanupNodeCapture(ctx, nc); err != nil || clean {
		t.Fatalf("cleanup freed lock before observed worker deletion: %t %v", clean, err)
	}
	var live corev1.ConfigMap
	if err := r.Get(ctx, client.ObjectKeyFromObject(anchor), &live); err != nil {
		t.Fatal("anchor deleted before draining worker")
	}
	if clean, err := r.cleanupNodeCapture(ctx, nc); err != nil || clean {
		t.Fatalf("cleanup did not wait for anchor GC: %t %v", clean, err)
	}
	if clean, err := r.cleanupNodeCapture(ctx, nc); err != nil || !clean {
		t.Fatalf("cleanup failed to finish: %t %v", clean, err)
	}
	var p corev1.Pod
	if err := r.Get(ctx, client.ObjectKeyFromObject(other), &p); err != nil {
		t.Fatal("deleted unrelated worker")
	}
}

func TestNodeCaptureDoesNotDeleteNamesakeJob(t *testing.T) {
	nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Name: "cap", UID: "capture-uid", Annotations: map[string]string{nodeCaptureNamespaceAnnotation: "diagnostics"}}}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: nodeCaptureName(nc) + "-worker", Namespace: "diagnostics", UID: "foreign"}}
	r := nodeReconcilerFixture(t, job)
	if _, err := r.deleteNodeWorkers(t.Context(), nc); err == nil {
		t.Fatal("accepted foreign job")
	}
	var live batchv1.Job
	if err := r.Get(t.Context(), types.NamespacedName{Namespace: job.Namespace, Name: job.Name}, &live); apierrors.IsNotFound(err) {
		t.Fatal("deleted foreign job")
	}
}

func TestNodeOptInPreservesLegacyCaptureLifecycle(t *testing.T) {
	r := nodeReconcilerFixture(t)
	for _, phase := range []gameplanev1alpha1.CapturePhase{gameplanev1alpha1.CapturePhasePending, gameplanev1alpha1.CapturePhaseRunning, gameplanev1alpha1.CapturePhaseCompleted} {
		nc := &gameplanev1alpha1.NetworkCapture{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{capturePodUIDAnnotation: "legacy-pod"}}, Status: gameplanev1alpha1.NetworkCaptureStatus{Phase: phase}}
		if node, err := r.useNodeCapture(t.Context(), nc); err != nil || node {
			t.Fatalf("legacy phase %s rerouted: %t %v", phase, node, err)
		}
		nc.Annotations[nodeCaptureNamespaceAnnotation] = "diagnostics"
		if node, err := r.useNodeCapture(t.Context(), nc); err != nil || !node {
			t.Fatalf("bound node phase %s lost lifecycle: %t %v", phase, node, err)
		}
	}
}
