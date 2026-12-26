package kube

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func tickNamespace(name, uid string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}}
}

func localTickRegistry() (*Registry, *kubefake.Clientset, scope.WorkloadIdentity) {
	typed := kubefake.NewClientset(tickNamespace("kube-system", "home-id"), tickNamespace(scope.DefaultNamespace, "old"))
	reg := NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, &Client{Typed: typed})
	return reg, typed, scope.WorkloadIdentity{Cluster: scope.DefaultCluster, RegistrationUID: "home-id", Namespace: scope.DefaultNamespace, NamespaceUID: "old"}
}

func tickResult(ctx context.Context, pin WorkloadClientPin, id scope.WorkloadIdentity) <-chan bool {
	result := make(chan bool, 1)
	go func() { result <- pin.CurrentStreamScope(ctx, id) }()
	return result
}

func TestStreamScopeBatchesOnlyPendingChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg, local, home := localTickRegistry()
		management := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1", "kind": "Cluster",
			"metadata": map[string]any{"name": "remote", "uid": "registration"},
		}})
		reg.SetManagement(&Client{Dynamic: management})
		remote := kubefake.NewClientset(tickNamespace(home.Namespace, "other"))
		reg.SetWithUID("remote", "registration", &Client{Typed: remote})
		away := scope.WorkloadIdentity{Cluster: "remote", RegistrationUID: "registration", Namespace: home.Namespace, NamespaceUID: "other"}
		a, b := reg.PinWorkloadClient(home.Cluster), reg.PinWorkloadClient(away.Cluster)
		checks := make([]<-chan bool, 0, 200)
		start := time.Now()
		for range 100 {
			checks = append(checks, tickResult(t.Context(), a, home), tickResult(t.Context(), b, away))
		}
		wrong := away
		wrong.NamespaceUID = home.NamespaceUID
		denied := tickResult(t.Context(), b, wrong)
		ctx, cancel := context.WithCancel(t.Context())
		cancelled := tickResult(ctx, a, home)
		synctest.Wait()
		cancel()
		if <-cancelled {
			t.Fatal("cancelled peer remained authorized")
		}
		for i, check := range checks {
			if !<-check {
				t.Fatalf("valid waiter %d denied", i)
			}
		}
		if <-denied {
			t.Fatal("wrong namespace generation reused a peer's decision")
		}
		// The virtual clock advances only when all callers block. One
		// enrollment window must cover both clusters and every subscriber.
		if elapsed := time.Since(start); elapsed != streamScopeWindow {
			t.Fatalf("parallel checks took %s, want one %s window", elapsed, streamScopeWindow)
		}
		if len(local.Actions()) != 2 || len(remote.Actions()) != 1 || len(management.Actions()) != 1 {
			t.Fatalf("want one live scope pair per cluster, got %d local, %d remote, %d registration reads",
				len(local.Actions()), len(remote.Actions()), len(management.Actions()))
		}
		if err := remote.CoreV1().Namespaces().Delete(t.Context(), away.Namespace, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if b.CurrentStreamScope(t.Context(), away) || !a.CurrentStreamScope(t.Context(), home) || len(local.Actions()) != 4 {
			t.Fatal("a later tick reused a completed result or lost an unrelated scope")
		}
	})
}

func TestEventScopeSeparatesFramesFromPeriodicChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg, typed, id := localTickRegistry()
		pin := reg.PinWorkloadClient(id.Cluster)
		ctx := t.Context()
		start := time.Now()
		periodic := tickResult(ctx, pin, id)
		const recipients = 32
		frames := make(chan bool, recipients)
		for range recipients {
			go func() { frames <- pin.CurrentEventScope(ctx, id) }()
		}
		wrong := id
		wrong.NamespaceUID = "replacement"
		mismatch := make(chan bool, 1)
		go func() { mismatch <- pin.CurrentEventScope(ctx, wrong) }()

		for range recipients {
			if !<-frames {
				t.Fatal("current event scope rejected")
			}
		}
		if <-mismatch {
			t.Fatal("event accepted a different namespace UID")
		}
		if elapsed := time.Since(start); elapsed != eventScopeWindow {
			t.Fatalf("event checks took %v, want %v", elapsed, eventScopeWindow)
		}
		if got := len(typed.Actions()); got != 2 {
			t.Fatalf("concurrent event checks made %d reads, want 2", got)
		}
		if !<-periodic {
			t.Fatal("current periodic scope rejected")
		}
		if elapsed := time.Since(start); elapsed != streamScopeWindow {
			t.Fatalf("periodic check took %v, want %v", elapsed, streamScopeWindow)
		}
		if got := len(typed.Actions()); got != 4 {
			t.Fatalf("event and periodic checks made %d reads, want 4", got)
		}
		if !pin.CurrentEventScope(ctx, id) {
			t.Fatal("later event scope rejected")
		}
		if got := len(typed.Actions()); got != 6 {
			t.Fatalf("checks including a later event made %d reads, want 6", got)
		}
	})
}

func TestStreamScopeDetachesBeforeLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg, typed, id := localTickRegistry()
		started, release := make(chan struct{}), make(chan struct{})
		reads := 0
		typed.PrependReactor("get", "namespaces", func(a ktesting.Action) (bool, runtime.Object, error) {
			if a.(ktesting.GetAction).GetName() != id.Namespace {
				return false, nil, nil
			}
			reads++
			if reads == 1 {
				close(started)
				<-release
				return true, tickNamespace(id.Namespace, id.NamespaceUID), nil
			}
			return true, tickNamespace(id.Namespace, "replacement"), nil
		})
		pin := reg.PinWorkloadClient(id.Cluster)
		first := tickResult(t.Context(), pin, id)
		<-started
		later := tickResult(t.Context(), pin, id)
		synctest.Wait()
		close(release)
		if !<-first || <-later || reads != 2 {
			t.Fatal("a later check shared a read already in progress")
		}
	})
}

func TestStreamScopeAbandonedOrReboundBeforeLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg, typed, id := localTickRegistry()
		pin := reg.PinWorkloadClient(id.Cluster)
		ctx, cancel := context.WithTimeout(t.Context(), streamScopeWindow/2)
		defer cancel()
		if pin.CurrentStreamScope(ctx, id) {
			t.Fatal("expired check returned a grant")
		}
		live := tickResult(t.Context(), pin, id)
		synctest.Wait()
		next := kubefake.NewClientset(tickNamespace("kube-system", "home-id"), tickNamespace(id.Namespace, id.NamespaceUID))
		reg.Set(id.Cluster, &Client{Typed: next})
		if <-live || len(typed.Actions()) != 0 || len(next.Actions()) != 0 {
			t.Fatal("an abandoned or replaced pin issued a lookup")
		}
		if !reg.PinWorkloadClient(id.Cluster).CurrentStreamScope(t.Context(), id) || len(next.Actions()) != 2 {
			t.Fatal("new pin did not get an independent read")
		}
	})
}

func TestStreamScopeServiceLifetime(t *testing.T) {
	type subscriberKey struct{}
	lifetime, stop := context.WithCancel(t.Context())
	defer stop()
	reg := NewRegistryWithContext(lifetime, scope.DefaultCluster)
	started := make(chan context.Context, 1)
	transport := responseRoundTripper(func(req *http.Request) (*http.Response, error) {
		started <- req.Context()
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	client, err := kubernetes.NewForConfig(&rest.Config{Host: "https://control.invalid", Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	reg.Set(scope.DefaultCluster, &Client{Typed: client})
	pin := reg.PinWorkloadClient(scope.DefaultCluster)
	id := scope.WorkloadIdentity{Cluster: scope.DefaultCluster, RegistrationUID: "home-id", Namespace: scope.DefaultNamespace, NamespaceUID: "old"}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	waitForLookup := func() context.Context {
		t.Helper()
		select {
		case request := <-started:
			if request.Value(subscriberKey{}) != nil {
				t.Fatal("shared read inherited a subscriber's context")
			}
			return request
		case <-ctx.Done():
			t.Fatal("scope lookup did not reach the client")
			return nil
		}
	}
	waitForStop := func(request context.Context) {
		t.Helper()
		select {
		case <-request.Done():
		case <-ctx.Done():
			t.Fatal("shared lookup kept running")
		}
	}

	subscriber := context.WithValue(ctx, subscriberKey{}, "private")
	single, leave := context.WithCancel(subscriber)
	defer leave()
	abandoned := tickResult(single, pin, id)
	first := waitForLookup()
	leave()
	waitForStop(first)
	if <-abandoned || lifetime.Err() != nil {
		t.Fatal("leaving must stop an abandoned read without stopping the service")
	}

	result := tickResult(subscriber, pin, id)
	second := waitForLookup()
	stop()
	waitForStop(second)
	if <-result || ctx.Err() != nil || pin.CurrentStreamScope(ctx, id) {
		t.Fatal("service shutdown must refuse pending and future lookups without canceling the caller")
	}
}
