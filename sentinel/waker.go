package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

// gameServerGVR identifies GameServer custom resources. A dynamic client
// against this GVR is all the sentinel needs — the RBAC Role the operator
// grants only allows get/patch on the resource, not its status subresource,
// and only for the one named GameServer this pod belongs to.
var gameServerGVR = schema.GroupVersionResource{
	Group:    "gameplane.local",
	Version:  "v1alpha1",
	Resource: "gameservers",
}

// newInClusterDynamicClient builds a dynamic client from in-cluster
// config. A dynamic client (rather than the typed operator/api/v1alpha1
// client) keeps this module's dependency graph light — it doesn't need
// controller-runtime — and is all that's needed for get/patch against one
// resource kind.
func newInClusterDynamicClient() (dynamic.Interface, error) {
	restCfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("in-cluster config: %w", err)
	}
	client, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("new dynamic client: %w", err)
	}
	return client, nil
}

// wakeRequester is the interface the connection handlers need from the
// wake path. *waker implements it against a real GameServer; tests
// substitute a fake dynamic client so the wake path is genuinely exercised
// rather than skipped or nil-panicking.
type wakeRequester interface {
	RequestWake(ctx context.Context) error
}

// waker patches the GameServer's idle-wake-requested annotation to signal
// the operator that this server should wake.
//
// It coalesces bursts: callers share the result of an in-flight patch, and
// successful patches suppress another call for minInterval. This keeps a port scan, or a pile of
// players reconnecting at once, from hammering the apiserver with patches —
// the operator only needs to see the annotation change once to act on it.
type waker struct {
	res          dynamic.ResourceInterface
	name         string
	minInterval  time.Duration
	patchTimeout time.Duration

	mu        sync.Mutex
	inFlight  *wakeAttempt
	lastPatch time.Time
}

type wakeAttempt struct {
	done           chan struct{}
	err            error
	callerCanceled bool
}

func newWaker(res dynamic.ResourceInterface, name string, minInterval time.Duration) *waker {
	return &waker{res: res, name: name, minInterval: minInterval, patchTimeout: defaultWakePatchTimeout}
}

// RequestWake stamps a fresh token onto the GameServer's
// idle-wake-requested annotation via a JSON merge patch (rather than a full
// object update), so any other annotations already on the object survive.
func (w *waker) RequestWake(ctx context.Context) (result error) {
	var attempt *wakeAttempt
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.mu.Lock()
		now := time.Now()
		if shared := w.inFlight; shared != nil {
			w.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-shared.done:
				// A live caller still owes a wake when the first caller's
				// context canceled the shared PATCH. Compete for a new shared
				// attempt within this caller's own remaining budget.
				if shared.callerCanceled {
					continue
				}
				return shared.err
			}
		}
		if !w.lastPatch.IsZero() && now.Sub(w.lastPatch) < w.minInterval {
			w.mu.Unlock()
			return nil
		}
		attempt = &wakeAttempt{done: make(chan struct{})}
		w.inFlight = attempt
		w.mu.Unlock()
		break
	}

	defer func() {
		w.mu.Lock()
		attempt.err = result
		attempt.callerCanceled = result != nil && ctx.Err() != nil
		w.inFlight = nil
		if result == nil {
			w.lastPatch = time.Now()
		}
		close(attempt.done)
		w.mu.Unlock()
	}()
	patchCtx, cancel := context.WithTimeout(ctx, w.patchTimeout)
	defer cancel()

	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]any{
				idleWakeRequestedAnnotation: wakeToken(),
			},
		},
	})
	if err != nil {
		return fmt.Errorf("encode wake patch: %w", err)
	}

	if err := retryWakePatch(patchCtx, func(attemptCtx context.Context) error {
		_, err := w.res.Patch(attemptCtx, w.name, types.MergePatchType, patch, metav1.PatchOptions{})
		return err
	}); err != nil {
		return fmt.Errorf("patch %s annotation: %w", idleWakeRequestedAnnotation, err)
	}
	return nil
}

// wakeToken returns a value that differs from the previous call, so the
// operator (which compares this annotation against the "completed" one it
// stamps back) can tell a fresh wake was requested.
func wakeToken() string {
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}
