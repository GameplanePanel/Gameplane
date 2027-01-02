package main

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
)

func TestMetricsWaitForTheirCertificate(t *testing.T) {
	ca, _, _, err := pki.NewCA("gameplane-ca", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	issue := func(role pki.Role) pki.Material {
		material, err := ca.Issue(pki.Request{
			Identity: pki.Identity{Role: role, Namespace: "gameplane-system"}, DNSNames: []string{"localhost"},
			Serves: true, Calls: true, Lifetime: time.Hour,
		}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return material
	}
	type answer struct {
		material pki.Material
		err      error
	}
	current := make(chan answer, 1)
	current <- answer{err: errors.New("not issued yet")}
	source := pki.SourceFunc(func() (pki.Material, error) {
		now := <-current
		current <- now
		return now.material, now.err
	})

	// What controller-runtime does with the options.
	options := metricsOptions(":8080", source)
	if !options.SecureServing || options.BindAddress != ":8080" {
		t.Fatalf("options %+v", options)
	}
	config := &tls.Config{NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS12}
	for _, apply := range options.TLSOpts {
		apply(config)
	}
	if config.GetCertificate == nil {
		t.Fatal("controller-runtime would make a self-signed certificate")
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = server.Serve(tls.NewListener(listener, config)) }()
	t.Cleanup(func() { _ = server.Close() })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	scrape := func(role pki.Role) error {
		own := issue(role)
		client := &http.Client{Transport: pki.Client{
			Source: pki.SourceFunc(func() (pki.Material, error) { return own, nil }), Expect: pki.Expect{Role: pki.RoleOperator},
		}.Transport()}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost:"+port+"/metrics", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
	if err := scrape(pki.RoleMonitoring); err == nil {
		t.Error("a scrape before the certificate exists succeeded")
	}
	<-current
	current <- answer{material: issue(pki.RoleOperator)}
	if err := scrape(pki.RoleMonitoring); err != nil {
		t.Errorf("a scrape: %v", err)
	}
	if err := scrape(pki.RoleAPI); err == nil {
		t.Error("the API's certificate was let in")
	}
}
