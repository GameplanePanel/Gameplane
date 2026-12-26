package kubestore

import (
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

func partList(namespace, name, label string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: map[string]string{PartsLabel: label}},
		Data:       map[string]string{issuer.PartsKey: `[{"role":"web","calls":true}]`},
	}
}

func TestIssuerOnKubernetes(t *testing.T) {
	client := fake.NewClientset(
		partList("system", "gameplane-pki-parts", "true"), partList("other", "not-ours", "true"), partList("system", "unmarked", "false"))
	store := New(client, "system")
	lists, err := store.PartLists(t.Context())
	if err != nil || len(lists) != 1 || lists["gameplane-pki-parts"] == nil {
		t.Fatalf("part lists %v, %v", lists, err)
	}
	loop, err := issuer.New(issuer.Config{Store: store, Namespace: "system"})
	if err != nil {
		t.Fatal(err)
	}
	if err := loop.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	web, err := client.CoreV1().Secrets("system").Get(t.Context(), "gameplane-pki-web", metav1.GetOptions{})
	if err != nil || web.Type != corev1.SecretTypeTLS || len(web.Data[pki.CAFile]) == 0 {
		t.Fatalf("certificate Secret %+v, %v", web, err)
	}
	ca, err := client.CoreV1().Secrets("system").Get(t.Context(), issuer.CASecret, metav1.GetOptions{})
	if err != nil || ca.Type != corev1.SecretTypeOpaque {
		t.Fatalf("CA Secret type %s, %v", ca.Type, err)
	}
	for _, name := range []string{issuer.Status, issuer.CABundle} {
		if _, err := client.CoreV1().ConfigMaps("system").Get(t.Context(), name, metav1.GetOptions{}); err != nil {
			t.Error(err)
		}
	}

	// A repair keeps what somebody else put on the Secret.
	web.Labels["team"] = "ops"
	web.Data[pki.CertFile] = []byte("x")
	if _, err := client.CoreV1().Secrets("system").Update(t.Context(), web, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := loop.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	web, err = client.CoreV1().Secrets("system").Get(t.Context(), "gameplane-pki-web", metav1.GetOptions{})
	if err != nil || web.Labels["team"] != "ops" || string(web.Data[pki.CertFile]) == "x" {
		t.Fatalf("after repair: labels %v, %v", web.Labels, err)
	}
}

func TestErrorsAreTranslated(t *testing.T) {
	client := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "system", Name: "there"}})
	store := New(client, "system")
	if _, err := store.GetSecret(t.Context(), "system", "missing"); !errors.Is(err, issuer.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if err := store.UpdateSecret(t.Context(), &issuer.Secret{Namespace: "system", Name: "missing"}); !errors.Is(err, issuer.ErrNotFound) {
		t.Errorf("update of a missing Secret: %v", err)
	}
	if err := store.CreateSecret(t.Context(), &issuer.Secret{Namespace: "system", Name: "there"}); !errors.Is(err, issuer.ErrConflict) {
		t.Errorf("create over an existing Secret: %v", err)
	}
	if err := store.DeleteSecret(t.Context(), &issuer.Secret{Namespace: "system", Name: "there"}); err != nil {
		t.Errorf("delete: %v", err)
	}
	client.PrependReactor("*", "configmaps", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(corev1.Resource("configmaps"), "", errors.New("no"))
	})
	if _, err := store.PartLists(t.Context()); !apierrors.IsForbidden(err) {
		t.Errorf("part lists: %v", err)
	}
	if err := store.Publish(t.Context(), issuer.Status, nil); !apierrors.IsForbidden(err) {
		t.Errorf("publish: %v", err)
	}
}
