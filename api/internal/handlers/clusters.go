// Clusters wires the multi-cluster registration surface:
//
//   - GET    /clusters              — list registered remote clusters
//   - POST   /clusters              — register a new remote cluster
//   - DELETE /clusters/{name}       — unregister a cluster

package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// MountClusters registers only local discovery when no remote client is supplied.
func MountClusters(r chi.Router, reg *kube.Registry, k *kube.Client, ns string) {
	MountClustersWithSFTP(r, reg, k, ns, false, SFTPClusterMount{})
}

// MountClustersWithSFTP is MountClusters plus the per-cluster SFTP endpoint routes (spec 040, US4). The SFTP
// routes are registered for every install with a Sessions store, also when k is nil.
func MountClustersWithSFTP(r chi.Router, reg *kube.Registry, k *kube.Client, ns string, clusterOps bool, sftp SFTPClusterMount) {
	h := clustersHandler{reg: reg, k: k, namespace: ns, clusterOps: clusterOps}
	r.Route("/clusters", func(r chi.Router) {
		r.Get("/", h.list)
		if sftp.Sessions != nil {
			mountSFTPClusterRoutes(r, sftpClusterDeps{
				sessions:         sftp.Sessions,
				defaultCluster:   reg.DefaultID(),
				localAddress:     sftp.PublicAddress,
				exists:           clusterExists(reg.DefaultID(), k),
				localFingerprint: localSFTPFingerprint(sftp.Kube, sftp.Namespace, sftp.HostKeySecret),
			})
		}
		if k == nil {
			return
		}
		r.Post("/", h.create)
		r.Delete("/{name}", h.delete)
		r.Put("/{name}/kubeconfig", h.replaceKubeconfig)
		r.Put("/{name}/gateway", h.configureGateway)
		r.Delete("/{name}/gateway", h.removeGateway)
	})
}

// clusterKubeconfigSecretName returns the Kubernetes Secret name that POST /clusters
// generates for a cluster's kubeconfig.
func clusterKubeconfigSecretName(cluster string) string {
	return "cluster-" + cluster + "-kubeconfig"
}

// deleteClusterKubeconfigSecret deletes only the API's fixed-name or rotated
// kubeconfig credential. Legacy fixed names predate managed-by labelling;
// rotated names require both ownership labels. Other references are preserved.
func deleteClusterKubeconfigSecret(ctx context.Context, k *kube.Client, ns, cluster, secretName string) error {
	secret, err := clusterKubeconfigSecret(ctx, k, ns, cluster, secretName)
	if err != nil {
		return err
	}
	h := clustersHandler{k: k, namespace: ns}
	if !h.credentialDetached(ctx, cluster, secretName) {
		return apierrors.NewConflict(corev1.Resource("secrets"), secretName, errors.New("credential may still be in use"))
	}
	return k.Secrets(ns).Delete(ctx, secretName, metav1.DeleteOptions{Preconditions: objectDeletePreconditions(secret)})
}

func identifiedCredential(secret *corev1.Secret, ns, name string) bool {
	return secret != nil && secret.Namespace == ns && secret.Name == name && secret.UID != "" &&
		secret.ResourceVersion != "" && secret.DeletionTimestamp == nil
}

func apiKubeconfigCredential(secret *corev1.Secret, ns, cluster, name string) bool {
	if !identifiedCredential(secret, ns, name) || !ownedKubeconfigSecretName(cluster, name) || secret.Labels[kube.ClusterKubeconfigLabel] != "true" {
		return false
	}
	// A legacy fixed name can predate managed-by. Never adopt an explicitly
	// different manager, or an unlabeled immutable rotation.
	manager, marked := secret.Labels[ManagedByLabel]
	return manager == managedByValue || !marked && name == clusterKubeconfigSecretName(cluster)
}

func clusterKubeconfigSecret(ctx context.Context, k *kube.Client, ns, cluster, secretName string) (*corev1.Secret, error) {
	// Permit the legacy fixed name and API-generated immutable rotations.
	if !ownedKubeconfigSecretName(cluster, secretName) {
		return nil, apierrors.NewNotFound(corev1.Resource("secrets"), secretName)
	}

	// Fetch the Secret to check its labels.
	secret, err := k.Secrets(ns).Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	if !apiKubeconfigCredential(secret, ns, cluster, secretName) {
		return nil, apierrors.NewNotFound(corev1.Resource("secrets"), secretName)
	}

	return secret, nil
}

type clustersHandler struct {
	reg        *kube.Registry
	k          *kube.Client
	namespace  string
	clusterOps bool
}

func (h clustersHandler) managementCurrent(ctx context.Context) bool {
	rt := access.RuntimeFrom(ctx)
	return ctx.Err() == nil && accessRuntimeReady(rt) && h.reg == rt.Registry && h.k != nil && h.reg.Management() == h.k
}

func (h clustersHandler) canRegister(ctx context.Context) bool {
	return h.managementCurrent(ctx) && rbac.RegistrationMatches(ctx, "", rbac.RegistrationCollection, "cluster:register")
}

func (h clustersHandler) admitRegistration(w http.ResponseWriter, req *http.Request, name, key string) bool {
	ctx := req.Context()
	if !h.managementCurrent(ctx) || !rbac.RegistrationAdmitted(ctx, name, key) {
		http.NotFound(w, req)
		return false
	}
	return true
}

// Each compare-and-swap retries against a new object. Verify both the original
// generation and current actor before issuing any credential or object write.
func (h clustersHandler) registrationMatches(ctx context.Context, name string, obj *unstructured.Unstructured, key string) bool {
	return obj != nil && obj.GetName() == name && obj.GetNamespace() == "" && obj.GetDeletionTimestamp() == nil &&
		h.managementCurrent(ctx) && rbac.RegistrationMatches(ctx, name, string(obj.GetUID()), key)
}

// A replacement or another registration can reference a fixed-name Secret
// through either field. Unreadable or incomplete evidence preserves it.
func (h clustersHandler) credentialDetached(ctx context.Context, cluster, name string) bool {
	ok, err := h.checkRegistrationCredential(ctx, cluster, name, false)
	return err == nil && ok
}

// A create also requires the registration itself to be absent. Cleanup can
// follow a successful rotation, so it only requires the old name to be unused.
func (h clustersHandler) checkRegistrationCredential(ctx context.Context, cluster, name string, create bool) (bool, error) {
	store := h.k.Clusters()
	if store == nil || !h.managementCurrent(ctx) {
		return false, errors.New("management store unavailable")
	}
	available, err := walkRegistrations(ctx, store, func(current *unstructured.Unstructured) bool {
		return (!create || current.GetName() != cluster) && kube.RegistrationExcludesCredential(current, name)
	})
	if err != nil {
		slog.Warn("cannot verify registration credential references", "cluster", cluster)
		return false, errors.New("registration credential verification failed")
	}
	if !available {
		return false, nil
	}
	// The original name can be reused during enumeration.
	current, err := store.Get(ctx, cluster, metav1.GetOptions{})
	if !h.managementCurrent(ctx) {
		return false, errors.New("management store changed")
	}
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return !create && kube.RegistrationExcludesCredential(current, name) && current.GetName() == cluster, nil
}

// clusterRegistryView is the public projection of a remote cluster. Never includes kubeconfig data.
type clusterRegistryView struct {
	AccessScopes        []string              `json:"accessScopes"`
	RegistrationActions []string              `json:"registrationActions"`
	CanReadSFTP         bool                  `json:"canReadSftp"`
	ClusterOps          *bool                 `json:"clusterOps,omitempty"`
	RegistrationUID     string                `json:"registrationUID,omitempty"`
	Credentials         *registrationPresence `json:"credentials,omitempty"`
	CanViewInventory    bool                  `json:"canViewInventory"`
	CanViewHealth       bool                  `json:"canViewHealth"`
	Name                string                `json:"name"`
	DisplayName         string                `json:"displayName"`
	Phase               string                `json:"phase"`
	Message             string                `json:"message,omitempty"`
	ServerVersion       string                `json:"serverVersion,omitempty"`
	LastCheckTime       string                `json:"lastCheckTime,omitempty"`
	// ControlPlaneNamespace is the operator control-plane namespace of the
	// remote install, where its security settings ConfigMap lives (spec 030, OD-10 A).
	ControlPlaneNamespace string `json:"controlPlaneNamespace,omitempty"`
}

type registrationPresence struct {
	Kubeconfig bool `json:"kubeconfig"`
	Gateway    bool `json:"gateway"`
}

type clusterCreateReq struct {
	Name                  string `json:"name"`
	DisplayName           string `json:"displayName"`
	Kubeconfig            string `json:"kubeconfig"`
	ControlPlaneNamespace string `json:"controlPlaneNamespace,omitempty"`
}

// defaultClusterControlPlaneNamespace is recorded when a registration names no
// control-plane namespace.
const defaultClusterControlPlaneNamespace = "gameplane"

type clustersListResp struct {
	Items       []clusterRegistryView `json:"items"`
	CanRegister bool                  `json:"canRegister"`
}

func registrationActions(policy rbac.RegistrationPolicy, uid string, local bool) []string {
	keys := []string{"cluster:remove", "cluster:configureGateway", "cluster:replaceKubeconfig"}
	if local {
		keys = []string{"cluster:joinNode", "cluster:issueKubeconfig"}
	}
	allowed := make([]string, 0, len(keys))
	if uid == "" {
		return allowed
	}
	for _, key := range keys {
		if policy.Allows(key, uid) {
			allowed = append(allowed, key)
		}
	}
	return allowed
}

// Advertise only managed scopes in which the caller can actually read roles
// or assignments. "*" is a separate cluster-wide operation.
func readableAccessScopes(u *auth.User, cluster string) []string {
	scopes := []string{}
	for _, ns := range append([]string{"*"}, scope.AllowedNamespaces...) {
		if u.Can("scopeRoles:read", true, cluster, ns) || u.Can("bindings:read", true, cluster, ns) {
			scopes = append(scopes, ns)
		}
	}
	return scopes
}

func (h clustersHandler) list(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	caller := auth.UserFromContext(ctx)
	if caller == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return
	}
	rt := access.RuntimeFrom(ctx)
	rows, err := h.registrations(ctx, rt)
	var p discoveryPolicy
	if err == nil {
		p, err = h.discovery(ctx, rt, caller, rows)
	}
	if errors.Is(err, errScopeDenied) {
		accountDenied(w, req)
		return
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	out := clustersListResp{Items: make([]clusterRegistryView, 0)}
	_, token := auth.MCPTokenFromContext(ctx)
	if h.k != nil && !token {
		out.CanRegister = p.registrations.Allows("cluster:register", rbac.RegistrationCollection)
	}
	for _, row := range rows {
		if !p.visible(row) {
			continue
		}
		inventory := p.user.InventoryOn(row.name)
		registryRead := p.registrations.Allows("cluster:registrations:read", row.uid)
		item := clusterRegistryView{
			Name: row.name, CanViewInventory: inventory.Nodes, CanViewHealth: inventory.Health,
			AccessScopes: []string{}, RegistrationActions: registrationActions(p.registrations, row.uid, row.remote == nil),
			CanReadSFTP: p.sftp.CanRead(row.name, row.uid),
		}
		if !token {
			item.AccessScopes = readableAccessScopes(p.user, row.name)
		}
		if registryRead {
			item.RegistrationUID = row.uid
		}
		if row.remote == nil {
			// Issuers need the local capability even when their role
			// cannot read cluster health. Other views receive no hint.
			if !token && registryRead && len(item.RegistrationActions) > 0 {
				item.ClusterOps = &h.clusterOps
			}
			if registryRead || inventory.Health {
				item.Phase = "Healthy"
			}
		} else {
			h.projectRegistration(&item, row.remote, inventory, registryRead)
		}
		out.Items = append(out.Items, item)
	}
	writeJSON(w, out)
}

func (h clustersHandler) projectRegistration(item *clusterRegistryView, registration *unstructured.Unstructured, inventory auth.ClusterInventory, registryRead bool) {
	item.DisplayName, _, _ = unstructured.NestedString(registration.Object, "spec", "displayName")
	if registryRead {
		ref, _, _ := unstructured.NestedString(registration.Object, "spec", "kubeconfigSecret", "name")
		item.Credentials = &registrationPresence{Kubeconfig: ref != "", Gateway: gatewayCredentialName(registration) != ""}
	}
	if !inventory.Health && !registryRead {
		return
	}
	if inventory.Full {
		item.ControlPlaneNamespace, _, _ = unstructured.NestedString(registration.Object, "spec", "controlPlaneNamespace")
		if item.ControlPlaneNamespace == "" {
			item.ControlPlaneNamespace = defaultClusterControlPlaneNamespace
		}
	}
	item.Phase, _, _ = unstructured.NestedString(registration.Object, "status", "phase")
	if inventory.Full {
		item.Message, _, _ = unstructured.NestedString(registration.Object, "status", "message")
	}
	if inventory.Health {
		item.ServerVersion, _, _ = unstructured.NestedString(registration.Object, "status", "serverVersion")
		item.LastCheckTime, _, _ = unstructured.NestedString(registration.Object, "status", "lastCheckTime")
	}
	if client, ok := h.reg.Get(item.Name); !ok || client == nil || client.Typed == nil {
		item.Phase = "Unhealthy"
		if inventory.Health {
			item.Message = "Cluster connection is unavailable"
		}
	}
}

func (h clustersHandler) create(w http.ResponseWriter, req *http.Request) {
	if !h.admitRegistration(w, req, "", "cluster:register") {
		return
	}
	var in clusterCreateReq
	if !decodeAccessRequest(w, req, &in) {
		return
	}

	// Validate name.
	if !dnsLabelRE.MatchString(in.Name) {
		httperr.WriteCode(w, req, http.StatusBadRequest,
			errors.New("name must be a DNS label (lowercase, digits, hyphens)"))
		return
	}
	if in.Name == h.reg.DefaultID() || in.Name == "*" {
		httperr.WriteCode(w, req, http.StatusBadRequest,
			errors.New("cluster name conflicts with reserved names"))
		return
	}

	// The control-plane namespace is a Kubernetes namespace name, so it must be
	// a DNS label. Empty means the default install namespace.
	controlPlaneNS := in.ControlPlaneNamespace
	if controlPlaneNS == "" {
		controlPlaneNS = defaultClusterControlPlaneNamespace
	}
	if !dnsLabelRE.MatchString(controlPlaneNS) {
		httperr.WriteCode(w, req, http.StatusBadRequest,
			errors.New("controlPlaneNamespace must be a DNS label (lowercase, digits, hyphens)"))
		return
	}

	// Validate kubeconfig.
	if in.Kubeconfig == "" {
		httperr.WriteCode(w, req, http.StatusBadRequest,
			errors.New("kubeconfig is required"))
		return
	}
	err := h.validateRemoteKubeconfig([]byte(in.Kubeconfig))
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid or disallowed kubeconfig"))
		return
	}

	// Create the kubeconfig Secret in the credentials namespace. The
	// managed-by label marks it as created by the API, which is what lets
	// DELETE /clusters/{name} remove it again.
	secretName := clusterKubeconfigSecretName(in.Name)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: h.namespace,
			Labels: map[string]string{
				kube.ClusterKubeconfigLabel: "true",
				ManagedByLabel:              managedByValue,
			},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			"kubeconfig": []byte(in.Kubeconfig),
		},
	}
	// Create the Cluster CR.
	clusterCR := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1",
			"kind":       "Cluster",
			"metadata": map[string]any{
				"name": in.Name,
			},
			"spec": map[string]any{
				"displayName": in.DisplayName,
				"kubeconfigSecret": map[string]any{
					"name": secretName,
					"key":  "kubeconfig",
				},
			},
		},
	}
	// Only an explicit value is written; the CRD default supplies "gameplane"
	// otherwise, so a registration without the field keeps its old shape.
	if in.ControlPlaneNamespace != "" {
		if spec, ok := clusterCR.Object["spec"].(map[string]any); ok {
			spec["controlPlaneNamespace"] = in.ControlPlaneNamespace
		}
	}
	if !h.canRegister(req.Context()) {
		http.NotFound(w, req)
		return
	}
	if h.k.RegisterCluster != nil {
		_, err = h.k.RegisterCluster(req.Context(), h.namespace, secret, clusterCR)
	} else if h.k.IsStandalone() {
		err = errors.New("atomic registration storage is unavailable")
	} else {
		err = h.registerKubernetesCluster(req.Context(), secret, clusterCR)
	}
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			httperr.WriteCode(w, req, http.StatusConflict, errors.New("cluster already exists"))
			return
		}
		httperr.Write(w, req, err)
		return
	}

	writeJSONCreated(w, clusterRegistryView{
		Name:                  in.Name,
		DisplayName:           in.DisplayName,
		Phase:                 "", // Will be populated by the operator
		ControlPlaneNamespace: controlPlaneNS,
	})
}

// Kubernetes cannot transact across a Secret and a CR. Pin cleanup to the
// credential we created and use a bounded independent context so cancellation
// does not strand it. An ambiguous CR write retains possibly-live credentials.
func (h clustersHandler) registerKubernetesCluster(ctx context.Context, secret *corev1.Secret, registration *unstructured.Unstructured) error {
	// A registration can outlive its fixed-name Secret. Never repair it by
	// accident under create authority. Replacement is a separate duty.
	name := registration.GetName()
	available, readErr := h.checkRegistrationCredential(ctx, name, secret.Name, true)
	if !h.canRegister(ctx) {
		return apierrors.NewNotFound(kube.GVRCluster.GroupResource(), name)
	}
	if readErr != nil {
		return readErr
	}
	if !available {
		return apierrors.NewAlreadyExists(kube.GVRCluster.GroupResource(), name)
	}
	created, err := h.k.Secrets(h.namespace).Create(ctx, secret, metav1.CreateOptions{})
	if err != nil {
		return err
	}
	if h.canRegister(ctx) {
		_, err = h.k.Clusters().Create(ctx, registration, metav1.CreateOptions{})
	} else {
		err = apierrors.NewNotFound(kube.GVRCluster.GroupResource(), name)
	}
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		h.cleanupKubeconfigCredential(cleanupCtx, name, created)
		return err
	}
	return nil
}

func (h clustersHandler) delete(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	if !h.admitRegistration(w, req, name, "cluster:remove") {
		return
	}

	// Reject deletion of the default cluster.
	if name == h.reg.DefaultID() {
		httperr.WriteCode(w, req, http.StatusBadRequest,
			errors.New("cannot delete the local cluster"))
		return
	}

	// Read the Cluster CR to find the Secret name.
	u, err := h.k.Clusters().Get(req.Context(), name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			httperr.WriteCode(w, req, http.StatusNotFound, err)
			return
		}
		httperr.Write(w, req, err)
		return
	}

	if !h.registrationMatches(req.Context(), name, u, "cluster:remove") {
		http.NotFound(w, req)
		return
	}
	// Pin deletion to the registration we read. A health update may advance
	// resourceVersion; a new registration with this name must survive.
	originalUID := u.GetUID()
	var kubeconfigSecret, gatewaySecret *corev1.Secret
	ctx := req.Context()
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := h.k.Clusters().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if current == nil || current.GetUID() != originalUID || current.GetDeletionTimestamp() != nil {
			return apierrors.NewNotFound(kube.GVRCluster.GroupResource(), name)
		}
		gatewaySecret = h.captureGatewayCredential(ctx, name, current)
		secretName, _, _ := unstructured.NestedString(current.Object, "spec", "kubeconfigSecret", "name")
		kubeconfigSecret, err = clusterKubeconfigSecret(ctx, h.k, h.namespace, name, secretName)
		if err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		if !h.registrationMatches(ctx, name, current, "cluster:remove") {
			return apierrors.NewNotFound(kube.GVRCluster.GroupResource(), name)
		}
		if err := h.k.Clusters().Delete(ctx, name, metav1.DeleteOptions{Preconditions: objectDeletePreconditions(current)}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		httperr.Write(w, req, err)
		return
	}

	// Drop the cluster's client now instead of waiting for the cluster
	// watch, so no request is dispatched through a removed registration.
	h.reg.RemoveIfUID(name, originalUID)
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), 5*time.Second)
	defer cancel()
	// Only remove credentials this API owns; external GitOps credentials survive.
	h.cleanupGatewayCredential(cleanupCtx, name, gatewaySecret)

	// Clean up the fixed-name or immutable rotated credential captured before
	// deletion. Legacy fixed names predate managed-by; rotated names require it.
	// UID/version preconditions preserve replacements and external references.
	if kubeconfigSecret != nil {
		// A blocked gateway read must not consume the kubeconfig's cleanup budget.
		credentialCtx, cancelCredential := context.WithTimeout(context.WithoutCancel(req.Context()), 5*time.Second)
		defer cancelCredential()
		h.cleanupKubeconfigCredential(credentialCtx, name, kubeconfigSecret)
	}

	w.WriteHeader(http.StatusNoContent)
}
