//go:build e2e

package e2e

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// featureClustersIdentity asks the API server who the credential is.
func featureClustersIdentity(ctx context.Context, client kubernetes.Interface) (authenticationv1.UserInfo, error) {
	review, err := client.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authenticationv1.SelfSubjectReview{}, metav1.CreateOptions{})
	if err != nil {
		return authenticationv1.UserInfo{}, err
	}
	return review.Status.UserInfo, nil
}

// Not parallel: it changes the shared release.
func TestFeatureClusters_ClusterOps(t *testing.T) {
	featureClustersEnvB(t)
	server := envInstance.Cfg.Host
	// The external address makes the issued credentials usable from here.
	featureHelm(t, "--set", "clusterOps.enabled=true", "--set", "clusterOps.externalAddress="+server)
	admin := featureAdmin(t)
	cluster := "fc-ops-" + featureClustersSuffix()
	featureClustersRegister(t, admin, cluster)

	t.Run("join command carries a working bootstrap token", func(t *testing.T) {
		var join struct{ Command, Token, CACertHash, Endpoint, ExpiresAt string }
		if err := json.Unmarshal(featureClustersExpect(t, admin, http.MethodPost, "/cluster/nodes:join", map[string]any{}, http.StatusOK), &join); err != nil {
			t.Fatal(err)
		}
		id, secret, ok := strings.Cut(join.Token, ".")
		if !ok || len(id) != 6 || len(secret) != 16 {
			t.Fatal("join token has not the bootstrap token shape")
		}
		secrets := envInstance.K8s.CoreV1().Secrets("kube-system")
		t.Cleanup(func() { _ = secrets.Delete(context.Background(), "bootstrap-token-"+id, metav1.DeleteOptions{}) })
		stored, err := secrets.Get(t.Context(), "bootstrap-token-"+id, metav1.GetOptions{})
		if err != nil || stored.Type != corev1.SecretTypeBootstrapToken || string(stored.Data["token-secret"]) != secret {
			t.Fatalf("bootstrap token Secret is missing or differs: %v", err)
		}
		cfg := rest.CopyConfig(envInstance.Cfg)
		if err := rest.LoadTLSFiles(cfg); err != nil {
			t.Fatal(err)
		}
		block, _ := pem.Decode(cfg.CAData)
		if block == nil {
			t.Fatal("no cluster CA")
		}
		ca, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(ca.RawSubjectPublicKeyInfo)
		hash := "sha256:" + hex.EncodeToString(sum[:])
		want := "kubeadm join " + strings.TrimPrefix(server, "https://") + " --token " + join.Token + " --discovery-token-ca-cert-hash " + hash
		if join.Command != want || join.CACertHash != hash {
			t.Fatal("join command does not name this cluster's endpoint, token and CA hash")
		}
		bearer := rest.AnonymousClientConfig(cfg)
		bearer.BearerToken = join.Token
		client, err := kubernetes.NewForConfig(bearer)
		if err != nil {
			t.Fatal(err)
		}
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			user, err := featureClustersIdentity(t.Context(), client)
			if err != nil {
				return false, err.Error()
			}
			return user.Username == "system:bootstrap:"+id && slices.Contains(user.Groups, "system:bootstrappers"),
				"token authenticates as " + user.Username
		})
	})

	t.Run("downloaded kubeconfig reads and cannot write", func(t *testing.T) {
		// Success needs the chart's CSR create and approve RBAC.
		raw := featureClustersExpect(t, admin, http.MethodPost, "/cluster/kubeconfig", map[string]any{}, http.StatusOK)
		cfg, err := clientcmd.RESTConfigFromKubeConfig(raw)
		if err != nil {
			t.Fatal("downloaded kubeconfig does not parse")
		}
		if cfg.Host != server {
			t.Fatalf("kubeconfig server = %q, want the external address %q", cfg.Host, server)
		}
		block, _ := pem.Decode(cfg.CertData)
		if block == nil {
			t.Fatal("kubeconfig has no client certificate")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if time.Until(cert.NotAfter) > 65*time.Minute {
			t.Errorf("client certificate lives until %s, want about an hour", cert.NotAfter)
		}
		client, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		user, err := featureClustersIdentity(t.Context(), client)
		if err != nil || user.Username != "gameplane:"+adminUsername || !slices.Contains(user.Groups, "gameplane:dashboard") {
			t.Fatalf("kubeconfig identity = %+v (%v)", user, err)
		}
		if _, err := client.CoreV1().Pods("gameplane-system").List(t.Context(), metav1.ListOptions{}); err != nil {
			t.Fatalf("list pods with the kubeconfig: %v", err)
		}
		_, err = client.CoreV1().Pods("gameplane-system").Create(t.Context(), &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "fc-ops-denied"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "busybox:1.36"}}},
		}, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
		if !apierrors.IsForbidden(err) {
			t.Fatalf("create pod with the kubeconfig: %v, want forbidden", err)
		}
		if _, err := client.CoreV1().Secrets("kube-system").List(t.Context(), metav1.ListOptions{}); !apierrors.IsForbidden(err) {
			t.Fatalf("list secrets with the kubeconfig: %v, want forbidden", err)
		}
	})

	t.Run("join and kubeconfig stay local while enabled", func(t *testing.T) {
		for _, path := range []string{"/cluster/nodes:join", "/cluster/kubeconfig"} {
			raw := featureClustersExpect(t, admin, http.MethodPost, path+"?cluster="+cluster, map[string]any{}, http.StatusNotImplemented)
			if featureClustersContains(raw, "not enabled") {
				t.Fatalf("%s: refused because the feature is off, not because the cluster is remote: %s", path, raw)
			}
		}
	})
}
