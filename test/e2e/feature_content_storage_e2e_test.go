//go:build e2e

package e2e

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	featureContentPanel    = "e2e-content-panel"
	featureContentDBClaim  = "e2e-content-db"
	featureContentKeyClaim = "e2e-content-key"
)

// TestFeatureContent_ReusedClaims installs a panel-only release onto claims
// that exist before it, then reinstalls it.
func TestFeatureContent_ReusedClaims(t *testing.T) {
	ctx := t.Context()
	p := &standalonePanel{t: t, password: recoveryRandom(t)}
	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envInstance.K8s.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: featureContentPanel},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create namespace: %v", err)
	}
	helm := func(ctx context.Context, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
		defer cancel()
		args = append(args, "--namespace", featureContentPanel, "--kube-context", envInstance.Context)
		out, err := exec.CommandContext(ctx, "helm", args...).CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		_, _ = helm(ctx, "uninstall", featureContentPanel, "--ignore-not-found", "--wait")
		_ = envInstance.K8s.CoreV1().Namespaces().Delete(ctx, featureContentPanel, metav1.DeleteOptions{})
	})
	claims := envInstance.K8s.CoreV1().PersistentVolumeClaims(featureContentPanel)
	for _, name := range []string{featureContentDBClaim, featureContentKeyClaim} {
		if _, err := claims.Create(ctx, &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("64Mi")},
				},
			},
		}, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create claim %s: %v", name, err)
		}
	}
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	allowed := standaloneAllowedCIDR(t)
	install := func(t *testing.T) {
		t.Helper()
		if out, err := helm(t.Context(), "install", featureContentPanel, chart, "--wait", "--timeout", "5m",
			"--set", "image.registry=gameplane-test,image.tag="+tag+",operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false",
			"--set", "api.remoteAllowedCIDRs[0]="+allowed,
			"--set", "api.storage.existingClaim="+featureContentDBClaim,
			"--set", "api.panelKey.storage.existingClaim="+featureContentKeyClaim); err != nil {
			t.Fatalf("helm install: %v: %s", err, out)
		}
	}

	t.Run("a fresh install mounts the existing claims and keeps them", func(t *testing.T) {
		install(t)
		d, err := envInstance.K8s.AppsV1().Deployments(featureContentPanel).Get(t.Context(), "gameplane-api", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		mounted := map[string]bool{}
		for _, v := range d.Spec.Template.Spec.Volumes {
			if v.PersistentVolumeClaim != nil {
				mounted[v.PersistentVolumeClaim.ClaimName] = true
			}
		}
		list, err := claims.List(t.Context(), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !mounted[featureContentDBClaim] || !mounted[featureContentKeyClaim] || len(list.Items) != 2 {
			t.Fatalf("mounted claims %v and %d claims in the namespace, want only the two existing ones", mounted, len(list.Items))
		}
		key := featureContentKeyDigest(t)
		out, err := envInstance.KubectlWithStdin(t.Context(), p.password+"\n",
			"exec", "-i", "-n", featureContentPanel, "deploy/gameplane-api", "-c", "api", "--",
			"/api", "bootstrap-admin", "--username=admin", "--password-stdin", "--force")
		if err != nil {
			t.Fatalf("bootstrap admin: %v: %s", err, out)
		}
		p.loginIn(featureContentPanel).Close()

		if out, err := helm(t.Context(), "uninstall", featureContentPanel, "--wait"); err != nil {
			t.Fatalf("helm uninstall: %v: %s", err, out)
		}
		install(t)
		// The account and the key are the ones from before the reinstall.
		p.loginIn(featureContentPanel).Close()
		if again := featureContentKeyDigest(t); again != key {
			t.Fatalf("panel key changed across the reinstall: %s then %s", key, again)
		}
	})
}

// featureContentKeyDigest hashes the generated panel key on its claim.
func featureContentKeyDigest(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	jobs := envInstance.K8s.BatchV1().Jobs(featureContentPanel)
	bg := metav1.DeletePropagationBackground
	root, backoff := int64(0), int32(1)
	job, err := jobs.Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "key-digest-"},
		Spec: batchv1.JobSpec{BackoffLimit: &backoff, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			RestartPolicy:   corev1.RestartPolicyNever,
			SecurityContext: &corev1.PodSecurityContext{RunAsUser: &root},
			Containers: []corev1.Container{{
				Name: "hash", Image: "busybox:1.36",
				Command:      []string{"sha256sum", "/key/panel.key"},
				VolumeMounts: []corev1.VolumeMount{{Name: "key", MountPath: "/key", ReadOnly: true}},
			}},
			Volumes: []corev1.Volume{{Name: "key", VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: featureContentKeyClaim},
			}}},
		}}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create key digest job: %v", err)
	}
	defer func() {
		_ = jobs.Delete(context.WithoutCancel(ctx), job.Name, metav1.DeleteOptions{PropagationPolicy: &bg})
	}()
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		got, err := jobs.Get(ctx, job.Name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return got.Status.Succeeded > 0, "key digest job not done"
	})
	out, err := envInstance.Kubectl(ctx, "logs", "-n", featureContentPanel, "job/"+job.Name)
	fields := strings.Fields(out)
	if err != nil || len(fields) < 1 || len(fields[0]) != 64 {
		t.Fatalf("key digest: %v %s", err, out)
	}
	return fields[0]
}
