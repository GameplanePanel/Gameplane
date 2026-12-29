//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// The TestFeature* tests fill what the other suites leave open in FEATURES.md.
// They run in the features-* buckets, only in a full run (docs/contributing.md
// "Testing every feature"). A bucket holds far more tests than the login
// limiter allows admin sign-ins, so they share one admin session.
var featureSession struct {
	sync.Mutex
	csrf string
	jar  http.CookieJar
}

// featureAdmin returns an admin client that reuses the bucket's one admin
// session behind a port-forward of its own, closed after the test's cleanups.
// It signs in again only when the session is gone. Tests must not sign this
// session out or call BootstrapAdmin, which ends it.
func featureAdmin(t *testing.T) *APIClient {
	t.Helper()
	featureSession.Lock()
	defer featureSession.Unlock()
	if featureSession.jar != nil {
		client := featureAnonymous(t)
		client.CSRF, client.HTTP.Jar = featureSession.csrf, featureSession.jar
		resp, _, err := client.Get("/users/me")
		if err == nil && resp.StatusCode == http.StatusOK {
			return client
		}
	}
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	client := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	client.retryMutationLimit = true
	featureSession.csrf, featureSession.jar = client.CSRF, client.HTTP.Jar
	return client
}

// featureAnonymous returns a client without a session, behind a port-forward
// that stays open for the test's cleanups.
func featureAnonymous(t *testing.T) *APIClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	t.Cleanup(cancel)
	local, stop := envInstance.portForwardContext(ctx, t, "gameplane-system", "svc/gameplane-api", 80)
	client := &APIClient{
		BaseURL:            fmt.Sprintf("http://127.0.0.1:%d", local),
		HTTP:               &http.Client{Jar: newInsecureCookieJar(), Timeout: 90 * time.Second},
		stop:               stop,
		retryMutationLimit: true,
	}
	t.Cleanup(client.Close)
	return client
}

// featureHelm changes the release for one test: it runs helm upgrade with
// --reuse-values and these extra arguments, and rolls the release back when
// the test ends. Port-forwards opened before it may be dead afterwards, so
// call it first. Tests that use it must not be parallel.
func featureHelm(t *testing.T, args ...string) {
	t.Helper()
	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	flags := []string{"--kube-context", envInstance.Context, "--namespace", "gameplane-system", "--wait", "--timeout", "5m"}
	run := func(command ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 6*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, "helm", append(command, flags...)...).CombinedOutput()
		return string(out), err
	}
	history, err := exec.CommandContext(t.Context(), "helm", "history", "gameplane", "--max", "1", "--output", "json",
		"--kube-context", envInstance.Context, "--namespace", "gameplane-system").CombinedOutput()
	if err != nil {
		t.Fatalf("helm history: %v\n%s", err, history)
	}
	revision := extractIntField(strings.ReplaceAll(string(history), " ", ""), "revision")
	if revision == "" {
		t.Fatalf("no revision in helm history: %s", history)
	}
	t.Cleanup(func() {
		if out, err := run("rollback", "gameplane", revision); err != nil {
			t.Errorf("helm rollback to %s: %v\n%s", revision, err, out)
		}
	})
	if out, err := run(append([]string{"upgrade", "gameplane", chart, "--reuse-values"}, args...)...); err != nil {
		t.Fatalf("helm upgrade %v: %v\n%s", args, err, out)
	}
}
