package controller

import (
	"context"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func repoSecret(data map[string]string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "nas", Namespace: "games"}, Data: map[string][]byte{}}
	for k, v := range data {
		s.Data[k] = []byte(v)
	}
	return s
}

func TestMissingRepoSecretKeysSFTP(t *testing.T) {
	cases := []struct {
		name string
		data map[string]string
		want []string
	}{
		{name: "s3 needs no ssh", data: map[string]string{"repo": "s3:host/b", "password": "p"}},
		{name: "sftp complete", data: map[string]string{"repo": "sftp:u@h:/p", "password": "p", repoSSHKeyKey: "k", repoSSHKnownHostsKey: "h"}},
		{name: "sftp without ssh", data: map[string]string{"repo": " sftp:u@h:/p", "password": "p"}, want: []string{repoSSHKeyKey, repoSSHKnownHostsKey}},
		{name: "sftp without known_hosts", data: map[string]string{"repo": "sftp:u@h:/p", "password": "p", repoSSHKeyKey: "k"}, want: []string{repoSSHKnownHostsKey}},
		{name: "nothing", data: nil, want: []string{"repo", "password"}},
	}
	for _, tc := range cases {
		got := missingRepoSecretKeys(repoSecret(tc.data))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	// stringData counts too (objects not yet read back from the API server).
	s := &corev1.Secret{StringData: map[string]string{"repo": "sftp:u@h:/p", "password": "p", repoSSHKeyKey: "k", repoSSHKnownHostsKey: "h"}}
	if got := missingRepoSecretKeys(s); len(got) != 0 {
		t.Errorf("stringData: got %v", got)
	}
}

func resticTestSpec() corev1.PodSpec {
	env := resticEnv("nas")
	return corev1.PodSpec{
		InitContainers: []corev1.Container{
			{Name: "restic-init", Env: env, Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")}}},
			{Name: "recovery-build", Env: []corev1.EnvVar{{Name: "OTHER", Value: "x"}}},
		},
		Containers: []corev1.Container{{Name: "restic", Env: env}},
	}
}

func TestAddRepoSSH(t *testing.T) {
	spec := resticTestSpec()
	addRepoSSH(&spec, "nas", "ghcr.io/gameplanepanel/agent:test", corev1.PullIfNotPresent)
	addRepoSSH(&spec, "nas", "ghcr.io/gameplanepanel/agent:test", corev1.PullIfNotPresent) // idempotent

	if len(spec.Volumes) != 2 || spec.Volumes[0].Name != repoSSHToolsVolume || spec.Volumes[1].Secret == nil {
		t.Fatalf("volumes = %+v", spec.Volumes)
	}
	sec := spec.Volumes[1].Secret
	if sec.SecretName != "nas" || *sec.DefaultMode != 0o444 || len(sec.Items) != 2 {
		t.Fatalf("secret volume = %+v", sec)
	}
	if len(spec.InitContainers) != 3 {
		t.Fatalf("init containers = %d", len(spec.InitContainers))
	}
	install := spec.InitContainers[0]
	if install.Name != "repo-ssh-tools" || install.Image != "ghcr.io/gameplanepanel/agent:test" ||
		strings.Join(install.Args, " ") != "install-ssh /repo-ssh-tools" || install.Resources.Limits.Memory().String() != "128Mi" {
		t.Fatalf("install container = %+v", install)
	}
	if install.SecurityContext == nil || !*install.SecurityContext.RunAsNonRoot {
		t.Fatalf("install security context = %+v", install.SecurityContext)
	}
	for _, c := range []corev1.Container{spec.InitContainers[1], spec.Containers[0]} {
		if len(c.VolumeMounts) != 2 || c.VolumeMounts[1].MountPath != "/gameplane-ssh" || !c.VolumeMounts[1].ReadOnly {
			t.Fatalf("%s mounts = %+v", c.Name, c.VolumeMounts)
		}
		last := c.Env[len(c.Env)-1]
		if last.Name != "PATH" || !strings.HasPrefix(last.Value, "/repo-ssh-tools:") {
			t.Fatalf("%s PATH = %+v", c.Name, last)
		}
	}
	if other := spec.InitContainers[2]; len(other.VolumeMounts) != 0 || len(other.Env) != 1 {
		t.Fatalf("container without RESTIC_REPOSITORY changed: %+v", other)
	}
}

func TestApplyRepoAccessRequiresLiveApproval(t *testing.T) {
	s := pointRepository("repo", "approved")
	s.Data["AWS_ACCESS_KEY_ID"] = []byte("fixture")
	c := fake.NewClientBuilder().WithObjects(s).Build()
	for _, tc := range []struct {
		name, uid string
		ok        bool
	}{
		{"repo", "approved", true}, {"repo", "other", false}, {"repo", "", false}, {"deleted", "approved", false},
	} {
		spec := resticTestSpec()
		err := applyRepoAccess(t.Context(), c, "ns", tc.name, map[string]string{accessDestinationUID: tc.uid}, &spec, "agent", corev1.PullAlways)
		if (err == nil) != tc.ok || hasEnv(&spec.Containers[0], "AWS_ACCESS_KEY_ID") != tc.ok {
			t.Fatalf("repository %q UID %q approved=%t: %v", tc.name, tc.uid, tc.ok, err)
		}
	}
}

func TestApplyRepoSSH(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithObjects(
		repoSecret(map[string]string{"repo": "sftp:u@h:/p", "password": "p", repoSSHKeyKey: "k", repoSSHKnownHostsKey: "h"}),
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s3", Namespace: "games"}, Data: map[string][]byte{"repo": []byte("s3:h/b")}},
	).Build()

	spec := resticTestSpec()
	if err := applyRepoAccess(ctx, c, "games", "s3", nil, &spec, "agent", corev1.PullAlways); err != nil {
		t.Fatal(err)
	}
	if len(spec.Volumes) != 0 || len(spec.InitContainers) != 2 {
		t.Fatalf("s3 repository changed the pod: %+v", spec)
	}
	if err := applyRepoAccess(ctx, c, "games", "nas", nil, &spec, "agent", corev1.PullAlways); err != nil {
		t.Fatal(err)
	}
	if spec.InitContainers[0].Name != "repo-ssh-tools" || spec.InitContainers[0].ImagePullPolicy != corev1.PullAlways {
		t.Fatalf("sftp repository: %+v", spec.InitContainers[0])
	}
	if err := applyRepoAccess(ctx, c, "games", "nas", nil, &corev1.PodSpec{}, "", ""); err == nil || !strings.Contains(err.Error(), "no agent image") {
		t.Fatalf("no agent image: %v", err)
	}
	missing := corev1.PodSpec{}
	if err := applyRepoAccess(ctx, c, "games", "missing", nil, &missing, "agent", ""); err != nil || len(missing.InitContainers) != 0 || len(missing.Volumes) != 0 {
		t.Fatalf("missing Secret: err=%v, spec=%+v", err, missing)
	}
}

func TestAddRepoCredentials(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithObjects(repoSecret(map[string]string{
		"repo": "s3:https://minio.lan:9000/b", "password": "p",
		"AWS_ACCESS_KEY_ID": "id", "AWS_SECRET_ACCESS_KEY": "secret", "UNRELATED": "x",
	})).Build()
	spec := resticTestSpec()
	for range 2 { // idempotent
		if err := applyRepoAccess(ctx, c, "games", "nas", nil, &spec, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if len(spec.InitContainers) != 2 || len(spec.Volumes) != 0 {
		t.Fatalf("credentials alone must not add the SSH helper: %+v", spec)
	}
	for _, ct := range []corev1.Container{spec.InitContainers[0], spec.Containers[0]} {
		var got []string
		for _, e := range ct.Env {
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == "nas" && e.Name == e.ValueFrom.SecretKeyRef.Key {
				got = append(got, e.Name)
			}
		}
		if !slices.Equal(got, []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"}) {
			t.Fatalf("%s credential env = %v", ct.Name, got)
		}
	}
	if other := spec.InitContainers[1]; len(other.Env) != 1 {
		t.Fatalf("container without RESTIC_REPOSITORY got credentials: %+v", other.Env)
	}
}
