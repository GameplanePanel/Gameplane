package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/tools/cache"
)

// tracker follows GameServers and their pods with one watch each.
type tracker struct {
	mu      sync.Mutex
	running map[string]time.Time // first time seen Running
	ready   map[string]time.Time // first time its pod was Ready
	gone    map[string]time.Time // time the object disappeared
	present map[string]bool
	pods    map[string]bool   // servers whose pod still exists
	stuck   map[string]string // phase and Ready message of servers not Running
	onPod   func(name string, ready bool, uid string)
}

func newTracker() *tracker {
	return &tracker{running: map[string]time.Time{}, ready: map[string]time.Time{}, gone: map[string]time.Time{}, present: map[string]bool{}, stuck: map[string]string{}, pods: map[string]bool{}}
}

func (t *tracker) observeServer(obj any) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return
	}
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	t.mu.Lock()
	defer t.mu.Unlock()
	t.present[u.GetName()] = true
	delete(t.gone, u.GetName())
	if phase == "Running" {
		delete(t.stuck, u.GetName())
		if _, seen := t.running[u.GetName()]; !seen {
			t.running[u.GetName()] = time.Now()
		}
		return
	}
	t.stuck[u.GetName()] = phase + ": " + readyMessage(u)
}

// readyMessage returns the message of the server's Ready condition.
func readyMessage(u *unstructured.Unstructured) string {
	conditions, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conditions {
		m, ok := c.(map[string]any)
		if ok && m["type"] == "Ready" {
			return fmt.Sprint(m["message"])
		}
	}
	return "no Ready condition"
}

// stuckReasons counts the servers that are not Running by reason.
func (t *tracker) stuckReasons() map[string]int {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]int{}
	for _, reason := range t.stuck {
		out[reason]++
	}
	return out
}

func (t *tracker) removeServer(obj any) {
	if d, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = d.Obj
	}
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.present, u.GetName())
	delete(t.stuck, u.GetName())
	delete(t.running, u.GetName())
	delete(t.ready, u.GetName())
	t.gone[u.GetName()] = time.Now()
}

func (t *tracker) runningAt(name string) (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.running[name]
	return at, ok
}

// runningNow reports whether the server is Running at this moment.
func (t *tracker) runningNow(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, stuck := t.stuck[name]
	return t.present[name] && !stuck
}

// stopped reports whether the server exists and has come to rest.
func (t *tracker) stopped(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	phase, _, _ := strings.Cut(t.stuck[name], ":")
	return phase == "Stopped" || phase == "Suspended"
}

func (t *tracker) podExists(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pods[name]
}

func (t *tracker) podReadyAt(name string) (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.ready[name]
	return at, ok
}

func (t *tracker) goneAt(name string) (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.gone[name]
	return at, ok && !t.pods[name]
}

// count is the number of GameServers and pods that still exist.
func (t *tracker) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.present) + len(t.pods)
}

func podReady(p *corev1.Pod) bool {
	if p.DeletionTimestamp != nil {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// observePod maps the StatefulSet pod "<server>-0" to its server.
func (t *tracker) observePod(obj any, deleted bool) {
	if d, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = d.Obj
	}
	p, ok := obj.(*corev1.Pod)
	if !ok || !strings.HasPrefix(p.Name, "sb-") || !strings.HasSuffix(p.Name, "-0") {
		return
	}
	server, ready := strings.TrimSuffix(p.Name, "-0"), !deleted && podReady(p)
	t.mu.Lock()
	if deleted {
		delete(t.pods, server)
		// A deletion counts as done when both the object and its pod are gone.
		if _, gone := t.gone[server]; gone {
			t.gone[server] = time.Now()
		}
	} else {
		t.pods[server] = true
	}
	if _, seen := t.ready[server]; ready && !seen {
		t.ready[server] = time.Now()
	}
	t.mu.Unlock()
	t.onPod(server, ready, string(p.UID))
}

// start runs both informers until ctx ends and waits for the first sync.
func (t *tracker) start(ctx context.Context, c *cluster) error {
	servers := dynamicinformer.NewFilteredDynamicSharedInformerFactory(c.dyn, 0, c.namespace,
		func(o *metav1.ListOptions) { o.LabelSelector = benchSelector })
	si := servers.ForResource(serverGVR).Informer()
	if _, err := si.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    t.observeServer,
		UpdateFunc: func(_, obj any) { t.observeServer(obj) },
		DeleteFunc: t.removeServer,
	}); err != nil {
		return err
	}
	pods := informers.NewSharedInformerFactoryWithOptions(c.kube, 0, informers.WithNamespace(c.namespace))
	pi := pods.Core().V1().Pods().Informer()
	if _, err := pi.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { t.observePod(obj, false) },
		UpdateFunc: func(_, obj any) { t.observePod(obj, false) },
		DeleteFunc: func(obj any) { t.observePod(obj, true) },
	}); err != nil {
		return err
	}
	servers.Start(ctx.Done())
	pods.Start(ctx.Done())
	syncCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if !cache.WaitForCacheSync(syncCtx.Done(), si.HasSynced, pi.HasSynced) {
		return errors.New("informers did not sync")
	}
	return nil
}

// waitFor polls cond until it is true or ctx ends.
func waitFor(ctx context.Context, every time.Duration, cond func() bool) error {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if cond() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
