package main

import (
	"fmt"
	"log/slog"

	"github.com/go-logr/logr"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/GameplanePanel/gameplane/operator/internal/controller"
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
