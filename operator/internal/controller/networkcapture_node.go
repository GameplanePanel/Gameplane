package controller

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
)

const nodeCaptureNamespaceAnnotation = "gameplane.local/capture-node-namespace"
const nodeCaptureNodeAnnotation = "gameplane.local/capture-node"
const nodeCaptureContainerAnnotation = "gameplane.local/capture-container-id"
const nodeCaptureFinishedAnnotation = "gameplane.local/capture-worker-finished"
const nodeCaptureFinalizer = "gameplane.local/node-capture-cleanup"
const nodeCaptureUIDLabel = "gameplane.local/capture-uid"
const nodeCaptureComponentLabel = "gameplane.local/capture-component"

func nodeCaptureName(nc *gameplanev1alpha1.NetworkCapture) string { return "capture-" + string(nc.UID) }
func (r *NetworkCaptureReconciler) nodeReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

func (r *NetworkCaptureReconciler) useNodeCapture(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture) (bool, error) {
	if nc.Annotations[nodeCaptureNamespaceAnnotation] != "" || controllerutil.ContainsFinalizer(nc, nodeCaptureFinalizer) {
		return true, nil
	}
	// A profile/opt-in change must not reinterpret an already-started legacy
	// capture as a new node worker or abandon its stop/retention protocol.
	if nc.Annotations[capturePodUIDAnnotation] != "" || nc.Status.Phase == gameplanev1alpha1.CapturePhaseRunning || isTerminalCapturePhase(nc.Status.Phase) {
		return false, nil
	}
	if r.RestrictedWorkloads {
		return true, nil
	}
	var gs gameplanev1alpha1.GameServer
	if err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: nc.Namespace, Name: nc.Spec.ServerRef.Name}, &gs); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if gs.Spec.Capture != nil && gs.Spec.Capture.NodeDiagnostic {
		return true, nil
	}
	var pod corev1.Pod
	if err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: nc.Namespace, Name: gs.Name + "-0"}, &pod); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return pod.Annotations[workloadSecurityLabel] == "restricted", nil
}

func nodeGameContainerID(pod *corev1.Pod) (string, error) {
	if pod.Spec.NodeName == "" || pod.UID == "" || pod.Spec.HostNetwork || pod.DeletionTimestamp != nil {
		return "", errors.New("node capture requires a live scheduled Pod with its own network namespace")
	}
	for _, c := range pod.Status.ContainerStatuses {
		if c.Name == "game" && c.State.Running != nil {
			id := strings.TrimPrefix(c.ContainerID, "containerd://")
			decoded, err := hex.DecodeString(id)
			if err != nil || len(decoded) != 32 || !strings.HasPrefix(c.ContainerID, "containerd://") {
				return "", errors.New("node capture currently supports Linux containerd targets only")
			}
			return c.ContainerID, nil
		}
	}
	return "", errors.New("game container is not running")
}

func nodeAffinity(name string) *corev1.Affinity {
	return &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{name}}}}}}}}
}

func nodeWorkerPodSpec(nc *gameplanev1alpha1.NetworkCapture, gs *gameplanev1alpha1.GameServer, pod *corev1.Pod, image string, pullPolicy corev1.PullPolicy, pvc, filter string, duration, size int64) (corev1.PodSpec, error) {
	id, err := nodeGameContainerID(pod)
	if err != nil {
		return corev1.PodSpec{}, err
	}
	if duration < 1 || duration > 3600 || size < 1 || size > 900*1024*1024 || filter == "" {
		return corev1.PodSpec{}, errors.New("node capture requires a filter, duration <= 3600s and size <= 900Mi")
	}
	raw, err := json.Marshal(map[string]any{"serverUID": string(gs.UID), "captureUID": string(nc.UID), "captureID": nc.Name, "podUID": string(pod.UID), "containerID": id, "node": pod.Spec.NodeName, "filter": filter, "durationSeconds": duration, "maxSizeBytes": size})
	if err != nil {
		return corev1.PodSpec{}, err
	}
	return corev1.PodSpec{
		HostPID: true, RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: ptrTo(false), Affinity: nodeAffinity(pod.Spec.NodeName), NodeSelector: map[string]string{"kubernetes.io/os": "linux"},
		Tolerations:                   append([]corev1.Toleration(nil), pod.Spec.Tolerations...),
		TerminationGracePeriodSeconds: ptrTo(int64(10)),
		SecurityContext:               &corev1.PodSecurityContext{RunAsUser: ptrTo(int64(0)), RunAsGroup: ptrTo(int64(65532)), FSGroup: ptrTo(int64(65532))},
		Volumes:                       []corev1.Volume{{Name: "captures", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: pvc}}}},
		Containers: []corev1.Container{{Name: "capture", Image: image, ImagePullPolicy: pullPolicy, Command: []string{"/capture-tool"}, Args: []string{"--node-worker"}, Env: []corev1.EnvVar{{Name: "NODE_CAPTURE_CONFIG", Value: string(raw)}}, VolumeMounts: []corev1.VolumeMount{{Name: "captures", MountPath: "/tmp/captures"}},
			Resources:       corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("64Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("256Mi")}},
			SecurityContext: &corev1.SecurityContext{RunAsUser: ptrTo(int64(0)), ReadOnlyRootFilesystem: ptrTo(true), AllowPrivilegeEscalation: ptrTo(false), Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}, Add: []corev1.Capability{"SYS_ADMIN", "SYS_PTRACE", "NET_RAW"}}, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined}},
		}},
	}, nil
}

func nodeAnchorMatches(anchor *corev1.ConfigMap, nc *gameplanev1alpha1.NetworkCapture) bool {
	return nc.UID != "" && anchor.UID != "" && anchor.ResourceVersion != "" &&
		anchor.Namespace == nc.Annotations[nodeCaptureNamespaceAnnotation] && anchor.Name == nodeCaptureName(nc) &&
		len(anchor.OwnerReferences) == 0 && anchor.Labels[nodeCaptureUIDLabel] == string(nc.UID)
}

func nodeChildMatches(obj client.Object, anchor *corev1.ConfigMap, nc *gameplanev1alpha1.NetworkCapture) bool {
	return nodeAnchorMatches(anchor, nc) && obj.GetUID() != "" && obj.GetResourceVersion() != "" &&
		obj.GetLabels()[nodeCaptureUIDLabel] == string(nc.UID) && soleController(obj, anchor, corev1.SchemeGroupVersion.WithKind("ConfigMap"))
}

// Orphan propagation can remove the Job and even the Pod's owner reference.
// Mutable labels select candidates. The immutable launch command, capture
// identity and mounted claim must still describe this exact diagnostic.
func nodeWorkerMatches(spec *corev1.PodSpec, nc *gameplanev1alpha1.NetworkCapture) bool {
	if !spec.HostPID || len(spec.Containers) == 0 || nc.UID == "" {
		return false
	}
	mounted := false
	for _, v := range spec.Volumes {
		if v.Name == "captures" && v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == nodeCaptureName(nc) {
			mounted = true
		}
	}
	if !mounted {
		return false
	}
	for _, c := range spec.Containers {
		if c.Name != "capture" || len(c.Command) != 1 || c.Command[0] != "/capture-tool" || len(c.Args) != 1 || c.Args[0] != "--node-worker" {
			continue
		}
		for _, env := range c.Env {
			if env.Name != "NODE_CAPTURE_CONFIG" {
				continue
			}
			var config struct {
				CaptureUID  string `json:"captureUID"`
				CaptureID   string `json:"captureID"`
				ServerUID   string `json:"serverUID"`
				PodUID      string `json:"podUID"`
				Node        string `json:"node"`
				ContainerID string `json:"containerID"`
			}
			if json.Unmarshal([]byte(env.Value), &config) != nil || config.CaptureUID != string(nc.UID) || config.CaptureID != nc.Name || config.ServerUID == "" || config.PodUID == "" || config.Node == "" || config.ContainerID == "" {
				return false
			}
			if uid := captureOwnerUID(nc.OwnerReferences, nc.Spec.ServerRef.Name); uid != "" && config.ServerUID != uid {
				return false
			}
			for k, v := range map[string]string{capturePodUIDAnnotation: config.PodUID, nodeCaptureNodeAnnotation: config.Node, nodeCaptureContainerAnnotation: config.ContainerID} {
				if pinned := nc.Annotations[k]; pinned != "" && pinned != v {
					return false
				}
			}
			return true
		}
	}
	return false
}

// Each capture gets a same-namespace anchor. Cross-namespace ownerReferences
// cannot link diagnostics to the NetworkCapture; its finalizer deletes this
// anchor in the recorded namespace and waits for foreground GC to finish.
func (r *NetworkCaptureReconciler) createNodeObject(ctx context.Context, obj client.Object, anchor *corev1.ConfigMap, nc *gameplanev1alpha1.NetworkCapture) error {
	obj.SetNamespace(anchor.Namespace)
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[nodeCaptureUIDLabel] = string(nc.UID)
	obj.SetLabels(labels)
	if err := controllerutil.SetControllerReference(anchor, obj, r.Scheme); err != nil {
		return err
	}
	if err := r.Create(ctx, obj); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		// Avoid carrying requested metadata across an AlreadyExists race.
		key := client.ObjectKeyFromObject(obj)
		obj.SetOwnerReferences(nil)
		obj.SetLabels(nil)
		if job, ok := obj.(*batchv1.Job); ok {
			job.Spec = batchv1.JobSpec{}
		}
		if err := r.nodeReader().Get(ctx, key, obj); err != nil {
			return err
		}
		if obj.GetDeletionTimestamp() != nil || !nodeChildMatches(obj, anchor, nc) {
			return errors.New("diagnostic resource identity collision")
		}
	}
	return nil
}

func (r *NetworkCaptureReconciler) ensureNodeArtifacts(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture, gs *gameplanev1alpha1.GameServer, pod *corev1.Pod) (*corev1.ConfigMap, error) {
	ns, name := nc.Annotations[nodeCaptureNamespaceAnnotation], nodeCaptureName(nc)
	anchor := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{nodeCaptureUIDLabel: string(nc.UID)}}}
	if err := r.Create(ctx, anchor); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return nil, err
		}
		anchor.Labels = nil
		if err := r.nodeReader().Get(ctx, client.ObjectKeyFromObject(anchor), anchor); err != nil {
			return nil, err
		}
	}
	if !nodeAnchorMatches(anchor, nc) || anchor.DeletionTimestamp != nil {
		return nil, errors.New("diagnostic anchor identity collision")
	}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}}}
	if class := r.nodeDiagnostics().StorageClass; class != "" {
		pvc.Spec.StorageClassName = &class
	}
	if err := r.createNodeObject(ctx, pvc, anchor, nc); err != nil {
		return nil, err
	}
	if err := r.ensureNodeCertificate(ctx, anchor, nc); err != nil {
		return nil, err
	}
	image := r.CaptureSidecarImage
	if image == "" {
		image = DefaultCaptureSidecarImage
	}
	files := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-files", Labels: map[string]string{nodeCaptureComponentLabel: "artifacts"}}, Spec: corev1.PodSpec{
		AutomountServiceAccountToken: ptrTo(false), Affinity: nodeAffinity(pod.Spec.NodeName),
		Tolerations:     append([]corev1.Toleration(nil), pod.Spec.Tolerations...),
		SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptrTo(true), RunAsUser: ptrTo(int64(65532)), RunAsGroup: ptrTo(int64(65532)), FSGroup: ptrTo(int64(65532)), SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
		Volumes:         []corev1.Volume{{Name: "captures", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: name}}}, {Name: "tls", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: name + "-tls"}}}},
		Containers: []corev1.Container{{Name: "artifacts", Image: image, ImagePullPolicy: r.ImagePullPolicies[image], Command: []string{"/capture-tool"}, Args: []string{"--artifacts-only"}, Env: []corev1.EnvVar{{Name: "GAMEPLANE_SERVER_UID", Value: string(gs.UID)}}, Ports: []corev1.ContainerPort{{Name: "capture", ContainerPort: 9091}}, VolumeMounts: []corev1.VolumeMount{{Name: "captures", MountPath: "/tmp/captures"}, {Name: "tls", MountPath: "/etc/tls", ReadOnly: true}},
			Resources:       corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse("128Mi")}},
			SecurityContext: &corev1.SecurityContext{RunAsNonRoot: ptrTo(true), ReadOnlyRootFilesystem: ptrTo(true), AllowPrivilegeEscalation: ptrTo(false), Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
		}},
	}}
	if err := r.createNodeObject(ctx, files, anchor, nc); err != nil {
		return nil, err
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name + "-agent"}, Spec: corev1.ServiceSpec{Selector: map[string]string{nodeCaptureUIDLabel: string(nc.UID), nodeCaptureComponentLabel: "artifacts"}, Ports: []corev1.ServicePort{{Name: "capture", Port: 9091, TargetPort: intstr.FromInt32(9091)}}}}
	if err := r.createNodeObject(ctx, svc, anchor, nc); err != nil {
		return nil, err
	}
	return anchor, nil
}

func (r *NetworkCaptureReconciler) ensureNodeCertificate(ctx context.Context, anchor *corev1.ConfigMap, nc *gameplanev1alpha1.NetworkCapture) error {
	authority, err := r.nodeCertificateAuthority(ctx, anchor)
	if err != nil {
		return err
	}
	key := types.NamespacedName{Namespace: anchor.Namespace, Name: anchor.Name + "-tls"}
	var existing corev1.Secret
	err = r.nodeReader().Get(ctx, key, &existing)
	if err == nil {
		if existing.DeletionTimestamp != nil || existing.Type != corev1.SecretTypeTLS || !nodeChildMatches(&existing, anchor, nc) {
			return errors.New("diagnostic certificate identity collision")
		}
		if authority.current(&existing) {
			return nil
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	m, err := authority.issue()
	if err != nil {
		return err
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, Annotations: map[string]string{caFingerprintAnnotation: authority.fingerprint}}, Type: corev1.SecretTypeTLS, Data: certificateData(m)}
	if existing.UID != "" {
		existing.Data = sec.Data
		existing.Annotations = sec.Annotations
		return r.Update(ctx, &existing)
	}
	return r.createNodeObject(ctx, sec, anchor, nc)
}

// nodeAuthority issues the certificate of a diagnostic capture Pod.
type nodeAuthority struct {
	fingerprint string
	issue       func() (pki.Material, error)
	// current reports whether the Pod can keep the certificate it has.
	current func(*corev1.Secret) bool
}

func (r *NetworkCaptureReconciler) nodeCertificateAuthority(ctx context.Context, anchor *corev1.ConfigMap) (nodeAuthority, error) {
	pod := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: anchor.Name, Namespace: anchor.Namespace}}
	if r.InstallCertificates != nil {
		ca, err := r.InstallCertificates.authority(ctx)
		if err != nil {
			return nodeAuthority{}, err
		}
		request := pki.Request{
			Identity: pki.Identity{Role: pki.RoleCapture, Namespace: anchor.Namespace, Server: anchor.Name},
			DNSNames: agentDNSNames(pod), Serves: true, Lifetime: r.InstallCertificates.Lifetime,
		}
		return nodeAuthority{
			fingerprint: ca.Fingerprint(),
			issue:       func() (pki.Material, error) { return ca.Issue(request, time.Now()) },
			// The files stay for a day or longer, which a certificate need not.
			current: func(sec *corev1.Secret) bool {
				m := pki.Material{Cert: sec.Data[corev1.TLSCertKey], Key: sec.Data[corev1.TLSPrivateKeyKey], CA: sec.Data["ca.crt"]}
				_, current := ca.Current(m, request, r.InstallCertificates.RenewBefore, time.Now())
				return current
			},
		}, nil
	}
	var ca corev1.Secret
	if err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: r.AgentCASecretNamespace, Name: r.AgentCASecretName}, &ca); err != nil {
		return nodeAuthority{}, err
	}
	fingerprint := caCertFingerprint(ca.Data["ca.crt"])
	return nodeAuthority{
		fingerprint: fingerprint,
		issue: func() (pki.Material, error) {
			cert, key, err := parseAgentCA(ca.Data["ca.crt"], ca.Data["ca.key"])
			if err != nil {
				return pki.Material{}, err
			}
			certPEM, keyPEM, err := signAgentServerCert(cert, key, pod)
			return pki.Material{Cert: certPEM, Key: keyPEM, CA: ca.Data["ca.crt"]}, err
		},
		current: func(sec *corev1.Secret) bool {
			return sec.Annotations[caFingerprintAnnotation] == fingerprint && bytes.Equal(sec.Data["ca.crt"], ca.Data["ca.crt"])
		},
	}, nil
}

func (r *NetworkCaptureReconciler) deleteNodeWorkers(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture) (bool, error) {
	ns := nc.Annotations[nodeCaptureNamespaceAnnotation]
	if ns == "" {
		return true, nil
	}
	var job batchv1.Job
	err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: ns, Name: nodeCaptureName(nc) + "-worker"}, &job)
	if err == nil {
		var anchor corev1.ConfigMap
		if readErr := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: ns, Name: nodeCaptureName(nc)}, &anchor); readErr != nil {
			return false, readErr
		}
		if !nodeChildMatches(&job, &anchor, nc) || !nodeWorkerMatches(&job.Spec.Template.Spec, nc) {
			return false, errors.New("diagnostic worker identity collision")
		}
		if job.DeletionTimestamp == nil {
			if err := r.Delete(ctx, &job, client.PropagationPolicy(metav1.DeletePropagationForeground), client.Preconditions{UID: &job.UID, ResourceVersion: &job.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
				return false, err
			}
		}
	} else if !apierrors.IsNotFound(err) {
		return false, err
	}
	var pods corev1.PodList
	if err := r.nodeReader().List(ctx, &pods, client.InNamespace(ns), client.MatchingLabels{nodeCaptureUIDLabel: string(nc.UID), nodeCaptureComponentLabel: "worker"}); err != nil {
		return false, err
	}
	// Independently drain orphan worker Pods too, including a Job deleted by
	// another actor with orphan propagation. Never free a capture lock early.
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.UID == "" || p.ResourceVersion == "" || !nodeWorkerMatches(&p.Spec, nc) {
			return false, errors.New("diagnostic worker Pod identity collision")
		}
		if err == nil && !soleJobController(p, &job) {
			return false, errors.New("diagnostic worker Pod belongs to another Job")
		}
		if apierrors.IsNotFound(err) && len(p.OwnerReferences) > 0 {
			ref := metav1.GetControllerOf(p)
			if len(p.OwnerReferences) != 1 || ref == nil || ref.UID == "" || ref.APIVersion != "batch/v1" || ref.Kind != "Job" || ref.Name != nodeCaptureName(nc)+"-worker" {
				return false, errors.New("orphan diagnostic Pod has another owner")
			}
		}
		if p.DeletionTimestamp == nil {
			if err := r.Delete(ctx, p, client.Preconditions{UID: &p.UID, ResourceVersion: &p.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
				return false, err
			}
		}
	}
	return apierrors.IsNotFound(err) && len(pods.Items) == 0, nil
}

func (r *NetworkCaptureReconciler) cleanupNodeCapture(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture) (bool, error) {
	drained, err := r.deleteNodeWorkers(ctx, nc)
	if err != nil || !drained {
		return false, err
	}
	ns := nc.Annotations[nodeCaptureNamespaceAnnotation]
	if ns == "" {
		return true, nil
	}
	var anchor corev1.ConfigMap
	if err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: ns, Name: nodeCaptureName(nc)}, &anchor); err != nil {
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	}
	if !nodeAnchorMatches(&anchor, nc) {
		return false, errors.New("diagnostic anchor identity collision")
	}
	if anchor.DeletionTimestamp == nil {
		if err := r.Delete(ctx, &anchor, client.PropagationPolicy(metav1.DeletePropagationForeground), client.Preconditions{UID: &anchor.UID, ResourceVersion: &anchor.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
			return false, err
		}
	}
	return false, nil
}

func (r *NetworkCaptureReconciler) nodeFail(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture, message string) (ctrl.Result, error) {
	drained, err := r.deleteNodeWorkers(ctx, nc)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !drained {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	return r.fail(ctx, nc, message)
}

// A recorded annotation identifies cleanup obligations, not permission to
// create privileged resources. Revalidate deployment authority on every pass.
func (r *NetworkCaptureReconciler) validateNodeCaptureNamespace(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture) (string, error) {
	diagnostics := r.nodeDiagnostics().Namespace
	if bound := nc.Annotations[nodeCaptureNamespaceAnnotation]; bound != "" && bound != diagnostics {
		return "node capture annotation must match the configured diagnostics namespace", nil
	}
	if diagnostics == "" {
		return "node diagnostics require cluster deployment opt-in and a configured diagnostics namespace", nil
	}
	if failure := nodeDiagnosticsNamespaceFailure(diagnostics, r.ProtectedNamespaces); failure != "" {
		return failure, nil
	}
	if diagnostics == nc.Namespace || diagnostics == r.AgentCASecretNamespace ||
		r.InstallCertificates != nil && diagnostics == r.InstallCertificates.Namespace {
		return "node diagnostics namespace must be separate from the games and control-plane namespaces", nil
	}
	var namespace corev1.Namespace
	if err := r.nodeReader().Get(ctx, types.NamespacedName{Name: diagnostics}, &namespace); err != nil {
		if apierrors.IsNotFound(err) {
			return "configured diagnostics namespace no longer exists", nil
		}
		return "", err
	}
	if namespace.Labels["pod-security.kubernetes.io/enforce"] != "privileged" {
		return "diagnostics namespace must explicitly permit privileged node diagnostics", nil
	}
	return "", nil
}

func (r *NetworkCaptureReconciler) reconcileNodeCapture(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture) (ctrl.Result, error) {
	if nc.DeletionTimestamp != nil {
		clean, err := r.cleanupNodeCapture(ctx, nc)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !clean {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		if err := r.releaseNodeCaptureLock(ctx, nc, ptrTo(metav1.Now())); err != nil {
			return ctrl.Result{}, err
		}
		controllerutil.RemoveFinalizer(nc, nodeCaptureFinalizer)
		return ctrl.Result{}, r.Update(ctx, nc)
	}
	namespaceFailure, err := r.validateNodeCaptureNamespace(ctx, nc)
	if err != nil {
		return ctrl.Result{}, err
	}
	if namespaceFailure != "" && !isTerminalCapturePhase(nc.Status.Phase) {
		return r.nodeFail(ctx, nc, namespaceFailure)
	}
	if isTerminalCapturePhase(nc.Status.Phase) {
		drained, err := r.deleteNodeWorkers(ctx, nc)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !drained {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		if nc.Status.CompletionTime == nil {
			nc.Status.CompletionTime = ptrTo(metav1.Now())
			return ctrl.Result{RequeueAfter: retentionPollInterval}, r.Status().Update(ctx, nc)
		}
		ttl := effectiveRetentionSeconds(nc.Spec.TTLSecondsAfterFinished, r.CaptureDefaultRetentionSeconds, r.CaptureMaxRetentionSeconds)
		if time.Now().Before(nc.Status.CompletionTime.Add(time.Duration(ttl) * time.Second)) {
			// Retained artifacts need certificate rotation even after the target
			// game Pod has gone away. No target or worker is recreated here.
			// Revoked namespace authority permits cleanup, never fresh writes
			// such as certificate rotation. Preserve the original retention clock.
			if ns := nc.Annotations[nodeCaptureNamespaceAnnotation]; ns != "" && namespaceFailure == "" {
				var anchor corev1.ConfigMap
				if err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: ns, Name: nodeCaptureName(nc)}, &anchor); err != nil {
					if !apierrors.IsNotFound(err) {
						return ctrl.Result{}, err
					}
				} else if !nodeAnchorMatches(&anchor, nc) || anchor.DeletionTimestamp != nil {
					return ctrl.Result{}, errors.New("diagnostic anchor identity collision")
				} else if err := r.ensureNodeCertificate(ctx, &anchor, nc); err != nil {
					return ctrl.Result{}, err
				}
			}
			return ctrl.Result{RequeueAfter: retentionPollInterval}, nil
		}
		return ctrl.Result{}, r.deleteExpiredCapture(ctx, nc)
	}
	var gs gameplanev1alpha1.GameServer
	if err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: nc.Namespace, Name: nc.Spec.ServerRef.Name}, &gs); err != nil {
		if apierrors.IsNotFound(err) {
			return r.nodeFail(ctx, nc, "target GameServer no longer exists")
		}
		return ctrl.Result{}, err
	}
	if !canBindCapture(nc, &gs) {
		return r.nodeFail(ctx, nc, "target GameServer identity changed")
	}
	if err := r.ensureOwnerReference(ctx, nc, &gs); err != nil {
		return ctrl.Result{}, err
	}
	if gs.DeletionTimestamp != nil {
		return r.nodeFail(ctx, nc, "target GameServer is terminating")
	}
	diagnostics := r.nodeDiagnostics().Namespace
	if !r.CaptureEnabled || diagnostics == "" || gs.Spec.Capture == nil || !gs.Spec.Capture.Enabled || !gs.Spec.Capture.NodeDiagnostic {
		return r.nodeFail(ctx, nc, "node diagnostics require cluster deployment opt-in and administrator spec.capture.nodeDiagnostic opt-in on this server")
	}
	if _, stop := nc.Annotations[stopRequestedAnnotation]; stop {
		drained, err := r.deleteNodeWorkers(ctx, nc)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !drained {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		if nc.Annotations[nodeCaptureFinishedAnnotation] == "" {
			nc.Annotations[nodeCaptureFinishedAnnotation] = time.Now().UTC().Format(time.RFC3339)
			if err := r.Update(ctx, nc); err != nil {
				return ctrl.Result{}, err
			}
		}
		return r.finishNodeCapture(ctx, nc, true)
	}
	if nc.Annotations[nodeCaptureFinishedAnnotation] != "" {
		drained, err := r.deleteNodeWorkers(ctx, nc)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !drained {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return r.finishNodeCapture(ctx, nc, false)
	}
	var pod corev1.Pod
	if err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			return r.nodeFail(ctx, nc, "target game Pod no longer exists")
		}
		return ctrl.Result{}, err
	}
	owned, err := capturePodOwnedBy(ctx, r.nodeReader(), &gs, &pod)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !owned {
		return r.nodeFail(ctx, nc, "target Pod is not controlled by this GameServer")
	}
	containerID, err := nodeGameContainerID(&pod)
	if err != nil {
		return r.nodeFail(ctx, nc, err.Error())
	}
	if bound := nc.Annotations[capturePodUIDAnnotation]; bound != "" && (bound != string(pod.UID) || nc.Annotations[nodeCaptureNodeAnnotation] != pod.Spec.NodeName || nc.Annotations[nodeCaptureContainerAnnotation] != containerID) {
		return r.nodeFail(ctx, nc, "target Pod, node or container identity changed")
	}
	if nc.Annotations[capturePodUIDAnnotation] == "" || !controllerutil.ContainsFinalizer(nc, nodeCaptureFinalizer) {
		var captures gameplanev1alpha1.NetworkCaptureList
		if err := r.nodeReader().List(ctx, &captures, client.InNamespace(nc.Namespace)); err != nil {
			return ctrl.Result{}, err
		}
		for i := range captures.Items {
			o := &captures.Items[i]
			if o.UID != nc.UID && o.DeletionTimestamp == nil && canBindCapture(o, &gs) && !isTerminalCapturePhase(o.Status.Phase) && (o.CreationTimestamp.Before(&nc.CreationTimestamp) || (o.CreationTimestamp.Equal(&nc.CreationTimestamp) && o.Name < nc.Name)) {
				return r.nodeFail(ctx, nc, "another capture is already in progress on this GameServer")
			}
		}
		if nc.Annotations == nil {
			nc.Annotations = map[string]string{}
		}
		nc.Annotations[nodeCaptureNamespaceAnnotation] = diagnostics
		// The add-on's record can change during a reconcile. Bind only the
		// namespace that passes the live checks; the next pass reports why not.
		if failure, err := r.validateNodeCaptureNamespace(ctx, nc); err != nil {
			return ctrl.Result{}, err
		} else if failure != "" {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		nc.Annotations[capturePodUIDAnnotation] = string(pod.UID)
		nc.Annotations[nodeCaptureNodeAnnotation] = pod.Spec.NodeName
		nc.Annotations[nodeCaptureContainerAnnotation] = containerID
		controllerutil.AddFinalizer(nc, nodeCaptureFinalizer)
		if err := r.Update(ctx, nc); err != nil {
			return ctrl.Result{}, err
		}
	}
	filter, failMessage, err := r.captureFilter(ctx, nc, &gs)
	if err != nil {
		return ctrl.Result{}, err
	}
	if failMessage != "" {
		return r.nodeFail(ctx, nc, failMessage)
	}
	duration, size := r.CaptureDefaultMaxDurationSeconds, r.CaptureDefaultMaxSizeBytes
	if nc.Spec.MaxDuration != nil {
		duration = int64(nc.Spec.MaxDuration.Seconds())
	}
	if nc.Spec.MaxSize != nil {
		size = nc.Spec.MaxSize.Value()
	}
	image := r.CaptureSidecarImage
	if image == "" {
		image = DefaultCaptureSidecarImage
	}
	spec, err := nodeWorkerPodSpec(nc, &gs, &pod, image, r.ImagePullPolicies[image], nodeCaptureName(nc), *filter, duration, size)
	if err != nil {
		return r.nodeFail(ctx, nc, err.Error())
	}
	anchor, err := r.ensureNodeArtifacts(ctx, nc, &gs, &pod)
	if err != nil {
		return ctrl.Result{}, err
	}
	var job batchv1.Job
	jobKey := types.NamespacedName{Namespace: anchor.Namespace, Name: anchor.Name + "-worker"}
	err = r.nodeReader().Get(ctx, jobKey, &job)
	if apierrors.IsNotFound(err) {
		if nc.Status.Phase == gameplanev1alpha1.CapturePhaseRunning {
			return r.nodeFail(ctx, nc, "node diagnostic worker disappeared")
		}
		if err := r.checkCaptureStart(ctx, nc, &gs, true); err != nil {
			return ctrl.Result{}, err
		}
		job = batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: jobKey.Name}, Spec: batchv1.JobSpec{BackoffLimit: ptrTo(int32(0)), ActiveDeadlineSeconds: ptrTo(duration + 30), Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{nodeCaptureUIDLabel: string(nc.UID), nodeCaptureComponentLabel: "worker"}}, Spec: spec}}}
		if err := r.createNodeObject(ctx, &job, anchor, nc); err != nil {
			return ctrl.Result{}, err
		}
	} else if err != nil {
		return ctrl.Result{}, err
	}
	if job.DeletionTimestamp != nil || !nodeChildMatches(&job, anchor, nc) || !nodeWorkerMatches(&job.Spec.Template.Spec, nc) {
		return ctrl.Result{}, errors.New("diagnostic worker identity collision")
	}
	if job.Status.Succeeded > 0 || job.Status.Failed > 0 {
		if job.Status.Failed > 0 {
			return r.nodeFail(ctx, nc, "node diagnostic worker failed; verify Linux containerd cgroups, node capabilities and storage")
		}
		nc.Annotations[nodeCaptureFinishedAnnotation] = time.Now().UTC().Format(time.RFC3339)
		if err := r.Update(ctx, nc); err != nil {
			return ctrl.Result{}, err
		}
		drained, err := r.deleteNodeWorkers(ctx, nc)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !drained {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return r.finishNodeCapture(ctx, nc, false)
	}
	if nc.Status.Phase != gameplanev1alpha1.CapturePhaseRunning {
		nc.Status.Phase = gameplanev1alpha1.CapturePhaseRunning
		nc.Status.StartTime = ptrTo(metav1.Now())
		nc.Status.Message = "node diagnostic capture running"
		if err := r.patchGameServerActiveCapture(ctx, &gs, nc, nil); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Status().Update(ctx, nc); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{RequeueAfter: time.Second}, nil
}

func (r *NetworkCaptureReconciler) finishNodeCapture(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture, stopped bool) (ctrl.Result, error) {
	if nc.Annotations[nodeCaptureNamespaceAnnotation] == "" {
		return r.fail(ctx, nc, "capture stopped before the node diagnostic worker started")
	}
	phase, packets, bytes, message, err := r.SidecarClient.GetCaptureStatus(ctx, nc.Annotations[nodeCaptureNamespaceAnnotation], nodeCaptureName(nc), nc.Name, captureOwnerUID(nc.OwnerReferences, nc.Spec.ServerRef.Name), string(nc.UID))
	if err != nil {
		finished, parseErr := time.Parse(time.RFC3339, nc.Annotations[nodeCaptureFinishedAnnotation])
		if parseErr != nil || time.Since(finished) > 2*time.Minute {
			if stopped {
				return r.fail(ctx, nc, "capture stopped before a completed artifact was available")
			}
			return r.fail(ctx, nc, "node diagnostic worker finished without an available artifact")
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	nc.Status.Phase = gameplanev1alpha1.CapturePhaseCompleted
	if phase != "completed" {
		nc.Status.Phase = gameplanev1alpha1.CapturePhaseFailed
	}
	nc.Status.PacketsWritten = packets
	nc.Status.BytesWritten = resource.NewQuantity(bytes, resource.BinarySI)
	nc.Status.Message = message
	nc.Status.CompletionTime = ptrTo(metav1.Now())
	if err := r.releaseNodeCaptureLock(ctx, nc, nc.Status.CompletionTime); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retentionPollInterval}, r.Status().Update(ctx, nc)
}

// A direct CR deletion can arrive before terminal status. Release only after
// worker drain and only for this capture/server incarnation; optimistic locking
// prevents a concurrent successor from losing its newly acquired pointer.
func (r *NetworkCaptureReconciler) releaseNodeCaptureLock(ctx context.Context, nc *gameplanev1alpha1.NetworkCapture, terminalTime *metav1.Time) error {
	var live gameplanev1alpha1.NetworkCapture
	if err := r.nodeReader().Get(ctx, client.ObjectKeyFromObject(nc), &live); err != nil {
		return client.IgnoreNotFound(err)
	}
	if live.UID != nc.UID || live.ResourceVersion != nc.ResourceVersion {
		return nil
	}
	var gs gameplanev1alpha1.GameServer
	if err := r.nodeReader().Get(ctx, types.NamespacedName{Namespace: nc.Namespace, Name: nc.Spec.ServerRef.Name}, &gs); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !captureOwnerMatches(nc, &gs) || gs.Status.Capture == nil || gs.Status.Capture.ActiveCapture == nil || *gs.Status.Capture.ActiveCapture != nc.Name {
		return nil
	}
	base := gs.DeepCopy()
	gs.Status.Capture.ActiveCapture = nil
	gs.Status.Capture.LastCaptureTime = terminalTime
	return r.Status().Patch(ctx, &gs, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
}
