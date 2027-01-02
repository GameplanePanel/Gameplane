package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/GameplanePanel/gameplane/operator/internal/controller"
	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
	"github.com/GameplanePanel/gameplane/pki/kubestore"
)

// setupLegacyReport makes the leader say what still runs on certificates from
// before the install CA.
func setupLegacyReport(mgr ctrl.Manager, namespace, caNamespace, caName string, games []string) error {
	client, err := kubernetes.NewForConfigAndClient(mgr.GetConfig(), mgr.GetHTTPClient())
	if err != nil {
		return fmt.Errorf("kube client: %w", err)
	}
	reporter := &controller.LegacyReporter{
		Reader: mgr.GetClient(), Status: mgr.GetAPIReader(), Publisher: kubestore.New(client, namespace),
		Namespace: namespace, CANamespace: caNamespace, CAName: caName, Namespaces: games,
	}
	if err := metrics.Registry.Register(reporter); err != nil {
		return fmt.Errorf("register the metric of old certificates: %w", err)
	}
	// A plain RunnableFunc runs on the leader only.
	if err := mgr.Add(manager.RunnableFunc(reporter.Run)); err != nil {
		return fmt.Errorf("add the report on old certificates: %w", err)
	}
	return nil
}

// secretHold is how long a Secret read from the API server is used again. A
// renewed certificate is in use this much later, long before the old one ends.
const secretHold = 30 * time.Second

// heldSecrets reads named Secrets from the API server and holds each for
// secretHold. The certificate Secrets are read on every connection and every
// reconcile, and the operator may get them only by name: the manager's cache
// would need to list all Secrets of their namespaces.
type heldSecrets struct {
	client.Reader
	now  func() time.Time
	mu   sync.Mutex
	held map[client.ObjectKey]heldSecret
}

type heldSecret struct {
	secret *corev1.Secret
	until  time.Time
}

func newHeldSecrets(reader client.Reader) *heldSecrets {
	return &heldSecrets{Reader: reader, now: time.Now, held: map[client.ObjectKey]heldSecret{}}
}

// Get returns the held Secret, or reads it. A failed read is never held.
func (h *heldSecrets) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	sec, ok := obj.(*corev1.Secret)
	if !ok {
		return h.Reader.Get(ctx, key, obj, opts...)
	}
	h.mu.Lock()
	entry, ok := h.held[key]
	h.mu.Unlock()
	if ok && h.now().Before(entry.until) {
		entry.secret.DeepCopyInto(sec)
		return nil
	}
	if err := h.Reader.Get(ctx, key, sec, opts...); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held[key] = heldSecret{secret: sec.DeepCopy(), until: h.now().Add(secretHold)}
	return nil
}

// ownCertificate reads the operator's certificate from its Secret rather than
// from a mount: a mount would hold the Pod back until the issuer has made it,
// and would show a renewed one a minute late.
func ownCertificate(reader client.Reader, namespace string) pki.Source {
	key := types.NamespacedName{Namespace: namespace, Name: issuer.Part{Role: pki.RoleOperator}.SecretName()}
	return pki.SourceFunc(func() (pki.Material, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var sec corev1.Secret
		if err := reader.Get(ctx, key, &sec); err != nil {
			return pki.Material{}, fmt.Errorf("get the operator's certificate %s: %w", key, err)
		}
		return pki.Material{Cert: sec.Data[pki.CertFile], Key: sec.Data[pki.KeyFile], CA: sec.Data[pki.CAFile]}, nil
	})
}

// legacyCertificate is the client certificate from before the install CA. It
// is mounted on upgraded installs only.
func legacyCertificate(cert, key, ca string) pki.Source {
	if cert == "" || key == "" || ca == "" {
		return nil
	}
	return pki.FileSource{Cert: cert, Key: key, CA: ca}
}
