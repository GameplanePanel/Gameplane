package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
	"github.com/GameplanePanel/gameplane/pki/kubestore"
)

// composeNamespace stands in the certificate names of a panel that runs
// without Kubernetes.
const composeNamespace = "compose"

// runPKI issues the certificates of an install that has no operator: "serve"
// in Kubernetes, "files" for Docker Compose.
func runPKI(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: api pki serve|files")
	}
	switch args[0] {
	case "serve":
		return servePKI(ctx, args[1:])
	case "files":
		return writePKIFiles(ctx, args[1:])
	}
	return fmt.Errorf("unknown pki command %q, want serve or files", args[0])
}

func servePKI(ctx context.Context, args []string) error {
	cfg := issuer.Config{Log: slog.Default()}
	var healthAddr string
	flags := flag.NewFlagSet("pki serve", flag.ContinueOnError)
	flags.StringVar(&cfg.Namespace, "namespace", "", "release namespace")
	flags.StringVar(&cfg.SuppliedCA, "ca-secret", "", "Secret with a CA of your own; empty creates one")
	flags.StringVar(&cfg.SuppliedCANamespace, "ca-secret-namespace", "", "namespace of --ca-secret; empty is the release namespace")
	flags.DurationVar(&cfg.Lifetime, "certificate-lifetime", pki.DefaultLifetime, "how long a certificate is valid")
	flags.DurationVar(&cfg.RenewBefore, "renew-before", pki.DefaultRenewBefore, "time left at which a certificate is renewed")
	flags.StringVar(&healthAddr, "health-addr", ":8081", "address of the health check")
	if err := flags.Parse(args); err != nil {
		return err
	}
	restConfig, err := rest.InClusterConfig()
	if err != nil {
		return fmt.Errorf("in-cluster config: %w", err)
	}
	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("kube client: %w", err)
	}
	cfg.Store = kubestore.New(client, cfg.Namespace)
	loop, err := issuer.New(cfg)
	if err != nil {
		return err
	}
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { return loop.Run(ctx) })
	group.Go(func() error { return serveHealth(ctx, healthAddr) })
	return group.Wait()
}

// serveHealth answers the kubelet and says nothing else.
func serveHealth(ctx context.Context, addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	server := &http.Server{
		Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	stopped := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stopped()
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve health check: %w", err)
	}
	return nil
}

func writePKIFiles(ctx context.Context, args []string) error {
	cfg := issuer.Config{Log: slog.Default(), Namespace: composeNamespace}
	var dir string
	var once bool
	var apiUser, webUser int
	flags := flag.NewFlagSet("pki files", flag.ContinueOnError)
	flags.StringVar(&dir, "dir", "/pki", "folder the certificates are written to")
	flags.BoolVar(&once, "once", false, "write what is missing or due and stop")
	flags.IntVar(&apiUser, "api-user", 65532, "user id of the API container, which owns its folder")
	flags.IntVar(&webUser, "web-user", 101, "user id of the web container, which owns its folder")
	flags.DurationVar(&cfg.Lifetime, "certificate-lifetime", pki.DefaultLifetime, "how long a certificate is valid")
	flags.DurationVar(&cfg.RenewBefore, "renew-before", pki.DefaultRenewBefore, "time left at which a certificate is renewed")
	if err := flags.Parse(args); err != nil {
		return err
	}
	api := issuer.Part{Role: pki.RoleAPI, DNSNames: []string{"gameplane-api", "api"}, Serves: true, Calls: true}
	web := issuer.Part{Role: pki.RoleWeb, DNSNames: []string{"web", "localhost"}, Serves: true, Calls: true}
	store, err := issuer.NewFileStore(dir, []issuer.Part{api, web}, map[string]int{
		api.SecretName(): apiUser, web.SecretName(): webUser,
	})
	if err != nil {
		return err
	}
	cfg.Store = store
	loop, err := issuer.New(cfg)
	if err != nil {
		return err
	}
	if once {
		return loop.Pass(ctx)
	}
	return loop.Run(ctx)
}

// serverCaller returns how the API or the gateway calls the parts of a game
// server with its own certificate, or nil without one. cert, key and ca are
// the shared client certificate from before the install CA.
func serverCaller(dir, cert, key, ca string) *pki.ServerCaller {
	if dir == "" {
		return nil
	}
	caller := &pki.ServerCaller{Source: pki.DirSource(dir)}
	if cert != "" && key != "" && ca != "" {
		caller.Legacy = pki.FileSource{Cert: cert, Key: key, CA: ca}
	}
	return caller
}
