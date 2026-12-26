package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/go-logr/logr"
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

// setupPartCertificates makes the leader issue the certificates of
// Gameplane's own parts. The issuer reads the API server directly: a cache of
// Secrets would need the right to list all of them in the release namespace.
func setupPartCertificates(mgr ctrl.Manager, cfg issuer.Config) error {
	client, err := kubernetes.NewForConfigAndClient(mgr.GetConfig(), mgr.GetHTTPClient())
	if err != nil {
		return fmt.Errorf("kube client: %w", err)
	}
	cfg.Store = kubestore.New(client, cfg.Namespace)
	cfg.Log = slog.New(logr.ToSlogHandler(ctrl.Log.WithName("pki")))
	loop, err := issuer.New(cfg)
	if err != nil {
		return err
	}
	if err := metrics.Registry.Register(controller.NewPartCertificateCollector(loop)); err != nil {
		return fmt.Errorf("register certificate metrics: %w", err)
	}
	// A plain RunnableFunc runs on the leader only.
	if err := mgr.Add(manager.RunnableFunc(loop.Run)); err != nil {
		return fmt.Errorf("add the issuer: %w", err)
	}
	return nil
}

// ownCertificate reads the operator's certificate from its Secret rather than
// from a mount: on the first start the operator issues it itself, and a mount
// would hold the Pod back or show the files a minute late.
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
