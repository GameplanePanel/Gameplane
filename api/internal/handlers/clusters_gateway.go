package handlers

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
)

const clusterGatewayLabel = "gameplane.local/agent-gateway-credentials"

type clusterGatewayRequest struct {
	URL        string `json:"url"`
	CACert     string `json:"caCert"`
	ClientCert string `json:"clientCert"`
	ClientKey  string `json:"clientKey"`
}

func gatewaySecretName(name string) string { return "cluster-" + name + "-gateway" }

func (h clustersHandler) configureGateway(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	if !h.admitRegistration(w, req, name, "cluster:configureGateway") {
		return
	}
	if name == h.reg.DefaultID() || !dnsLabelRE.MatchString(name) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("select a registered remote cluster"))
		return
	}
	var in clusterGatewayRequest
	if !strictJSONBody(w, req, &in, 1<<20) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid gateway configuration"))
		return
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.Opaque != "" {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("gateway URL must be an HTTPS origin"))
		return
	}
	if _, err := tls.X509KeyPair([]byte(in.ClientCert), []byte(in.ClientKey)); err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid gateway client certificate or key"))
		return
	}
	if err := h.k.RemoteAccess.ValidateURL(in.URL); err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("gateway destination is not allowed"))
		return
	}
	if !x509.NewCertPool().AppendCertsFromPEM([]byte(in.CACert)) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid gateway CA certificate"))
		return
	}
	registration, err := h.k.Clusters().Get(req.Context(), name, metav1.GetOptions{})
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if !h.registrationMatches(req.Context(), name, registration, "cluster:configureGateway") {
		httperr.Write(w, req, apierrors.NewNotFound(kube.GVRCluster.GroupResource(), name))
		return
	}
	old := h.captureGatewayCredential(req.Context(), name, registration)
	// Publish a new immutable credential object before switching the pointer.
	// Concurrent rotations can never combine one request's URL with another's key.
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		httperr.Write(w, req, err)
		return
	}
	secretName := gatewaySecretName(name) + "-" + hex.EncodeToString(nonce)
	immutable := true
	if !h.registrationMatches(req.Context(), name, registration, "cluster:configureGateway") {
		http.NotFound(w, req)
		return
	}
	created, err := h.k.Secrets(h.namespace).Create(req.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: h.namespace, Labels: map[string]string{
			clusterGatewayLabel: "true", ManagedByLabel: managedByValue,
		}},
		Immutable:  &immutable,
		Type:       corev1.SecretTypeOpaque,
		StringData: map[string]string{"ca.crt": in.CACert, "tls.crt": in.ClientCert, "tls.key": in.ClientKey},
	}, metav1.CreateOptions{})
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	err = h.updateGatewayRegistration(req.Context(), registration, map[string]any{
		"url": in.URL, "tlsSecretRef": map[string]any{"name": secretName},
	})
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), 5*time.Second)
	defer cancel()
	if err != nil {
		// An update may have committed before a transport failure. Retain the
		// credential when the live pointer cannot be checked safely.
		h.cleanupGatewayCredential(cleanupCtx, name, created)
		httperr.Write(w, req, err)
		return
	}
	h.cleanupGatewayCredential(cleanupCtx, name, old)

	w.WriteHeader(http.StatusNoContent)
}

func (h clustersHandler) removeGateway(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	if !h.admitRegistration(w, req, name, "cluster:configureGateway") {
		return
	}
	registration, err := h.k.Clusters().Get(req.Context(), name, metav1.GetOptions{})
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if !h.registrationMatches(req.Context(), name, registration, "cluster:configureGateway") {
		http.NotFound(w, req)
		return
	}
	old := h.captureGatewayCredential(req.Context(), name, registration)
	if err := h.updateGatewayRegistration(req.Context(), registration, nil); err != nil {
		httperr.Write(w, req, err)
		return
	}

	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), 5*time.Second)
	defer cancel()
	h.cleanupGatewayCredential(cleanupCtx, name, old)
	w.WriteHeader(http.StatusNoContent)
}

func gatewayCredentialName(registration *unstructured.Unstructured) string {
	name, _, _ := unstructured.NestedString(registration.Object, "spec", "agentGateway", "tlsSecretRef", "name")
	return name
}

func ownedGatewayName(cluster, secretName string) bool {
	// Preserve external references and support the original fixed-name API secret.
	base := gatewaySecretName(cluster)
	if secretName == base {
		return true
	}
	if !strings.HasPrefix(secretName, base+"-") || len(secretName) != len(base)+33 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(secretName, base+"-"))
	return err == nil
}

func (h clustersHandler) managedGatewayCredential(cluster, name string, secret *corev1.Secret) bool {
	return ownedGatewayName(cluster, name) && identifiedCredential(secret, h.namespace, name) &&
		secret.Labels[clusterGatewayLabel] == "true" && secret.Labels[ManagedByLabel] == managedByValue
}

// Capture the old identity while the original pointer is still live. Missing
// or slow credentials prevent cleanup without blocking registration removal.
func (h clustersHandler) captureGatewayCredential(ctx context.Context, cluster string, registration *unstructured.Unstructured) *corev1.Secret {
	name := gatewayCredentialName(registration)
	if !ownedGatewayName(cluster, name) {
		return nil
	}
	check, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	secret, err := h.k.Secrets(h.namespace).Get(check, name, metav1.GetOptions{})
	if err != nil || !h.managedGatewayCredential(cluster, name, secret) {
		return nil
	}
	return secret
}

func (h clustersHandler) cleanupGatewayCredential(ctx context.Context, cluster string, captured *corev1.Secret) {
	if captured == nil || !h.managedGatewayCredential(cluster, captured.Name, captured) {
		return
	}
	secretName := captured.Name
	check := func(secret *corev1.Secret) error {
		if !identifiedCredential(secret, h.namespace, secretName) ||
			secret.UID != captured.UID || secret.ResourceVersion != captured.ResourceVersion ||
			!h.credentialDetached(ctx, cluster, secretName) {
			return apierrors.NewNotFound(corev1.Resource("secrets"), secretName)
		}
		return nil
	}
	if err := deleteManagedSecretIf(ctx, h.k, h.namespace, secretName, clusterGatewayLabel, check); err != nil && !apierrors.IsNotFound(err) {
		slog.Warn("cluster gateway credential cleanup failed", "cluster", cluster)
	}
}

// A health status update may race configuration. Retry against fresh metadata,
// but never carry a gateway write across deletion/recreation of a registration.
func (h clustersHandler) updateGatewayRegistration(ctx context.Context, original *unstructured.Unstructured, gateway map[string]any) error {
	previous, _, err := unstructured.NestedMap(original.Object, "spec", "agentGateway")
	if err != nil {
		return err
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := h.k.Clusters().Get(ctx, original.GetName(), metav1.GetOptions{})
		if err != nil {
			return err
		}
		if current == nil || current.GetUID() != original.GetUID() || !h.registrationMatches(ctx, original.GetName(), current, "cluster:configureGateway") {
			return apierrors.NewNotFound(kube.GVRCluster.GroupResource(), original.GetName())
		}
		live, _, err := unstructured.NestedMap(current.Object, "spec", "agentGateway")
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(previous, live) {
			return apierrors.NewConflict(kube.GVRCluster.GroupResource(), original.GetName(), errors.New("gateway configuration changed; reload before updating"))
		}
		if gateway == nil {
			unstructured.RemoveNestedField(current.Object, "spec", "agentGateway")
		} else if err := unstructured.SetNestedMap(current.Object, gateway, "spec", "agentGateway"); err != nil {
			return err
		}
		_, err = h.k.Clusters().Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
}
