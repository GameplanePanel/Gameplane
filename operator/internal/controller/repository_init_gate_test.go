package controller

import (
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const gateRepo = "rest:http://restic.local/repo"

func gateSecret(ns, address string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "repo", Namespace: ns},
		Data:       map[string][]byte{"repo": []byte(address), "password": []byte("p")},
	}
}

func gateJob(ns, name, address string) *batchv1.Job {
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: ns, UID: types.UID(ns + "-" + name),
		Labels: map[string]string{repositoryLabel: repositoryHash(address)},
	}}
}

func gatePod(job *batchv1.Job, initExit int32) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: job.Name + "-pod", Namespace: job.Namespace,
			Labels:          map[string]string{batchv1.JobNameLabel: job.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job"))},
		},
		Status: corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{{
			Name:  repositoryInitContainer,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: initExit}},
		}}},
	}
}

func TestRepositoryHashNormalisesOnlySpaceAndTrailingSlash(t *testing.T) {
	want := repositoryHash(gateRepo)
	if len(want) != 32 {
		t.Fatalf("hash length = %d, want 32", len(want))
	}
	if got := repositoryHash(" " + gateRepo + "//\n"); got != want {
		t.Errorf("hash with spaces and slashes = %s, want %s", got, want)
	}
	if got := repositoryHash("rest:http://restic.local/Repo"); got == want {
		t.Error("addresses differing in case share a hash")
	}
}

func TestRepositoryGateAdmit(t *testing.T) {
	now := metav1.Now()
	finished := gateJob("a", "first", gateRepo)
	finished.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
	suspended := gateJob("a", "first", gateRepo)
	suspended.Spec.Suspend = ptrTo(true)
	deleting := gateJob("a", "first", gateRepo)
	deleting.DeletionTimestamp, deleting.Finalizers = &now, []string{"foregroundDeletion"}
	legacy := gateJob("a", "first", gateRepo)
	legacy.Labels = nil
	initialising := gateJob("a", "first", gateRepo)
	prepared := gateJob("a", "first", gateRepo)

	cases := []struct {
		name     string
		existing []client.Object
		want     bool
	}{
		{name: "no other job", want: true},
		{name: "job without a pod", existing: []client.Object{initialising}},
		{name: "init failed", existing: []client.Object{initialising, gatePod(initialising, 1)}},
		{name: "init succeeded", existing: []client.Object{prepared, gatePod(prepared, 0)}, want: true},
		{name: "other repository", existing: []client.Object{gateJob("a", "first", "rest:http://other/repo")}, want: true},
		{name: "other namespace, same repository", existing: []client.Object{gateJob("b", "first", gateRepo+"/")}},
		{name: "finished job", existing: []client.Object{finished}, want: true},
		{name: "suspended job", existing: []client.Object{suspended}, want: true},
		{name: "deleting job", existing: []client.Object{deleting}, want: true},
		{name: "unlabelled job from before the upgrade", existing: []client.Object{legacy}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			objs := append([]client.Object{gateSecret("a", gateRepo)}, tc.existing...)
			c := fake.NewClientBuilder().WithScheme(wipeScheme(t)).WithObjects(objs...).Build()
			job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "second", Namespace: "a"}}
			release, admitted, err := (&RepositoryGate{}).admit(t.Context(), c, job, "repo")
			if err != nil {
				t.Fatal(err)
			}
			if admitted {
				release()
			}
			if admitted != tc.want {
				t.Fatalf("admitted = %v, want %v", admitted, tc.want)
			}
			key := repositoryHash(gateRepo)
			if job.Labels[repositoryLabel] != key || job.Spec.Template.Labels[repositoryLabel] != key {
				t.Errorf("labels = %v / %v, want %s", job.Labels, job.Spec.Template.Labels, key)
			}
		})
	}
}

func TestRepositoryGateWithoutInstanceAdmits(t *testing.T) {
	job := gateJob("a", "second", gateRepo)
	var gate *RepositoryGate
	release, admitted, err := gate.admit(t.Context(), nil, job, "repo")
	if err != nil || !admitted {
		t.Fatalf("admitted = %v, err = %v", admitted, err)
	}
	release()
}

func TestRecoveryPointWaitsForRepository(t *testing.T) {
	r := rpFixture(t)
	r.RepositoryGate = &RepositoryGate{}
	secret := &corev1.Secret{}
	if err := r.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: "repo"}, secret); err != nil {
		secret = gateSecret("ns", gateRepo)
		if err := r.Create(t.Context(), secret); err != nil {
			t.Fatal(err)
		}
	}
	blocker := gateJob("elsewhere", "other", secretValue(secret, "repo"))
	if err := r.Create(t.Context(), blocker); err != nil {
		t.Fatal(err)
	}
	rpPassesUntil(t, r, func() bool {
		for _, c := range rpGetRestore(t, r).Status.Conditions {
			if c.Type == recoveryPointCondition && c.Reason == repositoryBusyReason {
				return true
			}
		}
		return false
	})
	if _, ok := rpGetJob(t, r, rpJobName); ok {
		t.Fatal("recovery-point Job created while the repository was being prepared")
	}
	if err := r.Delete(t.Context(), blocker); err != nil {
		t.Fatal(err)
	}
	job := rpWaitForRecoveryJob(t, r)
	if job.Labels[repositoryLabel] != blocker.Labels[repositoryLabel] {
		t.Errorf("repository label = %q", job.Labels[repositoryLabel])
	}
}
