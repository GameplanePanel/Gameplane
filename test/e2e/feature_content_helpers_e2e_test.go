//go:build e2e

package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

const featureContentFixtures = "../testdata/features/content/"

// featureContentApply applies one of the area's manifests and deletes its
// objects again when the test ends.
func featureContentApply(t *testing.T, name string) {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", "features", "content", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 2*time.Minute)
		defer cancel()
		if out, err := envInstance.Kubectl(ctx, "delete", "-f", path, "--ignore-not-found", "--cascade=foreground"); err != nil {
			t.Logf("delete %s: %v\n%s", name, err, out)
		}
	})
	envInstance.ApplyYAML(t, featureContentFixtures+name)
}

func featureContentDeploymentReady(t *testing.T, name string) {
	t.Helper()
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		var d *appsv1.Deployment
		d, err := envInstance.K8s.AppsV1().Deployments("gameplane-system").Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return d.Status.ReadyReplicas >= 1, name + " has no ready replica"
	})
}

// featureContentConfigMap creates a ConfigMap in gameplane-system for a fixture.
func featureContentConfigMap(t *testing.T, name string, files map[string][]byte) {
	t.Helper()
	maps := envInstance.K8s.CoreV1().ConfigMaps("gameplane-system")
	if err := maps.Delete(t.Context(), name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		t.Fatalf("delete old configmap %s: %v", name, err)
	}
	if _, err := maps.Create(t.Context(), &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		BinaryData: files,
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create configmap %s: %v", name, err)
	}
	t.Cleanup(func() {
		_ = maps.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{})
	})
}

// featureContentSecret creates a Secret and removes it when the test ends.
func featureContentSecret(t *testing.T, ns string, secret *corev1.Secret) {
	t.Helper()
	secrets := envInstance.K8s.CoreV1().Secrets(ns)
	if err := secrets.Delete(t.Context(), secret.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		t.Fatalf("delete old secret %s: %v", secret.Name, err)
	}
	if _, err := secrets.Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create secret %s: %v", secret.Name, err)
	}
	t.Cleanup(func() {
		_ = secrets.Delete(context.WithoutCancel(t.Context()), secret.Name, metav1.DeleteOptions{})
	})
}

// featureContentKey returns a new ed25519 key pair: the OpenSSH private key
// and the public key.
func featureContentKey(t *testing.T) ([]byte, ssh.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block), sshPub
}

// featureContentSSHServer stores a new host and client key for an SSH fixture
// in gameplane-system and returns what a client of it needs.
func featureContentSSHServer(t *testing.T, secretName, host string) (clientKey, knownHosts []byte) {
	t.Helper()
	hostKey, hostPub := featureContentKey(t)
	clientKey, clientPub := featureContentKey(t)
	featureContentSecret(t, "gameplane-system", &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName},
		Data: map[string][]byte{
			"host_key": hostKey,
			"id.pub":   ssh.MarshalAuthorizedKey(clientPub),
		},
	})
	line := knownhosts.Line([]string{net.JoinHostPort(host, "22")}, hostPub)
	return clientKey, []byte(line + "\n")
}

// featureContentCreate creates an object and, when the test ends, deletes it
// and waits for its finalizers.
func featureContentCreate(t *testing.T, resources dynamic.ResourceInterface, obj map[string]any) {
	t.Helper()
	u := &unstructured.Unstructured{Object: obj}
	if _, err := resources.Create(t.Context(), u, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create %s %s: %v", u.GetKind(), u.GetName(), err)
	}
	t.Cleanup(func() { featureContentDelete(t, resources, u.GetName()) })
}

func featureContentDelete(t *testing.T, resources dynamic.ResourceInterface, name string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Minute)
	defer cancel()
	err := resources.Delete(ctx, name, metav1.DeleteOptions{})
	// The operator counts a deleted server out a moment later.
	for templateInUse(err) && ctx.Err() == nil {
		time.Sleep(time.Second)
		err = resources.Delete(ctx, name, metav1.DeleteOptions{})
	}
	if err != nil && !apierrors.IsNotFound(err) {
		t.Errorf("delete %s: %v", name, err)
		return
	}
	for {
		if _, err := resources.Get(ctx, name, metav1.GetOptions{}); apierrors.IsNotFound(err) {
			return
		}
		select {
		case <-ctx.Done():
			t.Logf("%s was not gone in time", name)
			return
		case <-time.After(time.Second):
		}
	}
}

func featureContentObject(kind, ns, name string, spec map[string]any) map[string]any {
	meta := map[string]any{"name": name}
	if ns != "" {
		meta["namespace"] = ns
	}
	return map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       kind,
		"metadata":   meta,
		"spec":       spec,
	}
}

func featureContentGamePodReady(t *testing.T, gs string) {
	t.Helper()
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		pod, err := envInstance.K8s.CoreV1().Pods("gameplane-games").Get(t.Context(), gs+"-0", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		if pod.DeletionTimestamp == nil {
			for _, c := range pod.Status.ContainerStatuses {
				if c.Name == "game" && c.Ready {
					return true, ""
				}
			}
		}
		return false, "game container of " + gs + " not ready"
	})
}

// featureContentWaitStatus waits until a status string field reads want and
// returns the object.
func featureContentWaitStatus(t *testing.T, resources dynamic.ResourceInterface, name, field, want string, timeout time.Duration) *unstructured.Unstructured {
	t.Helper()
	var last *unstructured.Unstructured
	envInstance.Eventually(t, timeout, func() (bool, string) {
		got, err := resources.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		last = got
		value, _, _ := unstructured.NestedString(got.Object, "status", field)
		status, _, _ := unstructured.NestedMap(got.Object, "status")
		return value == want, name + ": status." + field + "=" + value + " want " + want + " " + asString(status["message"]) + asString(status["lastError"])
	})
	return last
}
