//go:build envtest

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestDestinations_CreateGetListDelete(t *testing.T) {
	router := destinationRouterFor(t, &access.Runtime{Store: secAuditStore(t), Registry: clusterTestRegistry(kubeC)})
	name := uniqueResourceName("dest")

	resp := do(t, router, http.MethodPost, "/backup-destinations", map[string]string{
		"name":     name,
		"url":      "s3:s3.example.com/bucket",
		"password": "supersecret",
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("POST status = %d; body=%s", resp.Code, resp.Body.String())
	}
	var created destinationView
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.Name != name || created.URL != "s3:s3.example.com/bucket" || !created.HasPassword {
		t.Errorf("create projection wrong: %+v", created)
	}

	t.Cleanup(func() {
		_ = kubeC.Typed.CoreV1().Secrets(scope.DefaultNamespace).
			Delete(context.Background(), name, metav1.DeleteOptions{})
	})

	// GET roundtrip
	resp = do(t, router, http.MethodGet, "/backup-destinations/"+name, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET status = %d; body=%s", resp.Code, resp.Body.String())
	}
	var got destinationView
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if got.Name != name || got.URL != "s3:s3.example.com/bucket" {
		t.Errorf("get projection wrong: %+v", got)
	}

	// LIST includes our destination
	resp = do(t, router, http.MethodGet, "/backup-destinations", nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("LIST status = %d; body=%s", resp.Code, resp.Body.String())
	}
	var listed destinationListResp
	_ = json.NewDecoder(resp.Body).Decode(&listed)
	found := false
	for _, d := range listed.Items {
		if d.Name == name {
			found = true
			if !d.HasPassword {
				t.Errorf("listed entry %q has no password flag", name)
			}
		}
	}
	if !found {
		t.Errorf("listed destinations missing %q", name)
	}

	// DELETE returns 204
	resp = do(t, router, http.MethodDelete, "/backup-destinations/"+name, nil)
	if resp.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d; body=%s", resp.Code, resp.Body.String())
	}

	// Subsequent GET is 404
	resp = do(t, router, http.MethodGet, "/backup-destinations/"+name, nil)
	if resp.Code != http.StatusNotFound {
		t.Errorf("post-delete GET status = %d, want 404; body=%s", resp.Code, resp.Body.String())
	}
}

// Plain GET on /backup-destinations must NOT return the password value
// in any field of the projection.
func TestDestinations_PasswordIsRedacted(t *testing.T) {
	router := destinationRouterFor(t, &access.Runtime{Store: secAuditStore(t), Registry: clusterTestRegistry(kubeC)})
	name := uniqueResourceName("redact")
	const pw = "the-password-must-not-leak"

	resp := do(t, router, http.MethodPost, "/backup-destinations", map[string]string{
		"name":     name,
		"url":      "s3:repo.example.com/x",
		"password": pw,
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("POST status = %d; body=%s", resp.Code, resp.Body.String())
	}
	t.Cleanup(func() {
		_ = kubeC.Typed.CoreV1().Secrets(scope.DefaultNamespace).
			Delete(context.Background(), name, metav1.DeleteOptions{})
	})

	for _, path := range []string{"/backup-destinations", "/backup-destinations/" + name} {
		r := do(t, router, http.MethodGet, path, nil)
		body := r.Body.String()
		if strings.Contains(body, pw) {
			t.Errorf("response body for %s leaks password: %s", path, body)
		}
	}
}

// A non-Gameplane Secret (no destinationLabel) is invisible to /backup-destinations.
// This protects against the route accidentally exposing arbitrary cluster secrets.
func TestDestinations_HidesUnlabeledSecrets(t *testing.T) {
	router := destinationRouterFor(t, &access.Runtime{Store: secAuditStore(t), Registry: clusterTestRegistry(kubeC)})
	name := uniqueResourceName("foreign")
	_, err := kubeC.Typed.CoreV1().Secrets(scope.DefaultNamespace).Create(
		context.Background(),
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: scope.DefaultNamespace},
			StringData: map[string]string{"url": "s3:other", "password": "p"},
		},
		metav1.CreateOptions{},
	)
	if err != nil {
		t.Fatalf("seed unlabeled secret: %v", err)
	}
	t.Cleanup(func() {
		_ = kubeC.Typed.CoreV1().Secrets(scope.DefaultNamespace).
			Delete(context.Background(), name, metav1.DeleteOptions{})
	})

	// LIST must not include the foreign secret.
	resp := do(t, router, http.MethodGet, "/backup-destinations", nil)
	body := resp.Body.String()
	if strings.Contains(body, name) {
		t.Errorf("list exposed unlabeled secret %q: %s", name, body)
	}

	// GET must return 404 even though the Secret exists.
	resp = do(t, router, http.MethodGet, "/backup-destinations/"+name, nil)
	if resp.Code != http.StatusNotFound {
		t.Errorf("GET unlabeled = %d, want 404", resp.Code)
	}

	// DELETE must also refuse to nuke the foreign secret.
	resp = do(t, router, http.MethodDelete, "/backup-destinations/"+name, nil)
	if resp.Code != http.StatusNotFound {
		t.Errorf("DELETE unlabeled = %d, want 404", resp.Code)
	}
	if _, err := kubeC.Typed.CoreV1().Secrets(scope.DefaultNamespace).
		Get(context.Background(), name, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		t.Errorf("foreign secret was deleted via /backup-destinations DELETE")
	}
}

// Repeating a POST for an existing destination updates the password
// in-place rather than failing with AlreadyExists.
func TestDestinations_RecreateIsRotation(t *testing.T) {
	router := destinationRouterFor(t, &access.Runtime{Store: secAuditStore(t), Registry: clusterTestRegistry(kubeC)})
	name := uniqueResourceName("rotate")

	for i, pw := range []string{"first-password", "second-password"} {
		resp := do(t, router, http.MethodPost, "/backup-destinations", map[string]string{
			"name":     name,
			"url":      "s3:s3.example.com/rot",
			"password": pw,
		})
		if resp.Code != http.StatusOK {
			t.Fatalf("POST iteration %d status = %d; body=%s", i, resp.Code, resp.Body.String())
		}
	}
	t.Cleanup(func() {
		_ = kubeC.Typed.CoreV1().Secrets(scope.DefaultNamespace).
			Delete(context.Background(), name, metav1.DeleteOptions{})
	})

	got, err := kubeC.Typed.CoreV1().Secrets(scope.DefaultNamespace).
		Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get final secret: %v", err)
	}
	// After a JSON merge patch with stringData, the apiserver lifts the
	// new value into Data (base64). Read it back and compare.
	if string(got.Data["password"]) != "second-password" {
		t.Errorf("password not rotated: have %q, want %q",
			string(got.Data["password"]), "second-password")
	}
}
