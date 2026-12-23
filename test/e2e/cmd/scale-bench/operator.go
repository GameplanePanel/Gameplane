package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	singleOpTimeout = 5 * time.Minute
	restartTimeout  = 5 * time.Minute
)

// singleOps times one create and one delete at a time.
func (b *bench) singleOps(ctx context.Context, s *Step) {
	var creates, deletes []float64
	for range b.cfg.singleOps {
		if ctx.Err() != nil {
			break
		}
		id := fmt.Sprintf("x%04d", b.extra)
		name := "sb-" + id
		b.extra++
		created, deleted, err := b.singleOp(ctx, id, name)
		if created > 0 {
			creates = append(creates, created.Seconds())
		}
		if deleted > 0 {
			deletes = append(deletes, deleted.Seconds())
		}
		if err != nil {
			s.addError("single op %s: %s", name, firstLine(err))
			break
		}
	}
	s.SingleOps = &SingleOps{Create: distOf(creates), Delete: distOf(deletes)}
}

func (b *bench) singleOp(ctx context.Context, id, name string) (created, deleted time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, singleOpTimeout)
	defer cancel()
	if err := b.c.createPV(ctx, id, name); err != nil {
		return 0, 0, err
	}
	start := time.Now()
	if err := b.c.createServer(ctx, name); err != nil {
		return 0, 0, err
	}
	if err := waitFor(ctx, 100*time.Millisecond, func() bool { _, ok := b.tr.runningAt(name); return ok }); err != nil {
		return 0, 0, fmt.Errorf("wait for Running: %w", err)
	}
	at, _ := b.tr.runningAt(name)
	created = at.Sub(start)
	start = time.Now()
	if err := b.c.deleteServer(ctx, name); err != nil {
		return created, 0, err
	}
	if err := waitFor(ctx, 100*time.Millisecond, func() bool { _, ok := b.tr.goneAt(name); return ok }); err != nil {
		return created, 0, fmt.Errorf("wait for deletion: %w", err)
	}
	at, _ = b.tr.goneAt(name)
	return created, at.Sub(start), b.c.deleteVolumes(ctx, name, id)
}

// restartOperator deletes the operator pods and times the recovery.
func (b *bench) restartOperator(ctx context.Context, s *Step) {
	ns := b.cfg.systemNamespace
	old, err := b.c.pods(ctx, ns, operatorComp)
	if err != nil || len(old) == 0 {
		s.addError("restart: no operator pod found: %v", err)
		return
	}
	progress("N=%d restarting the operator", s.N)
	ctx, cancel := context.WithTimeout(ctx, restartTimeout)
	defer cancel()
	seen := map[string]bool{}
	start := time.Now()
	for _, p := range old {
		seen[string(p.UID)] = true
		if err := b.c.kube.CoreV1().Pods(ns).Delete(ctx, p.Name, metav1.DeleteOptions{}); ignoreNotFound(err) != nil {
			s.addError("restart: delete %s: %v", p.Name, err)
			return
		}
	}
	out := &Restart{}
	s.Restart = out
	var fresh *corev1.Pod
	err = waitFor(ctx, 500*time.Millisecond, func() bool {
		pods, err := b.c.pods(ctx, ns, operatorComp)
		if err != nil {
			return false
		}
		for i := range pods {
			if !seen[string(pods[i].UID)] && podReady(&pods[i]) {
				fresh = &pods[i]
				return true
			}
		}
		return false
	})
	if err != nil {
		s.addError("restart: no new ready operator pod: %v", err)
		return
	}
	out.ReadySeconds = time.Since(start).Seconds()
	var firstZero time.Time
	lastErr := errors.New("workqueue never drained")
	err = waitFor(ctx, 2*time.Second, func() bool {
		samples, err := b.c.scrapeComponent(ctx, ns, operatorComp)
		if err != nil {
			lastErr, firstZero = err, time.Time{}
			return false
		}
		rss := sumBy(samples, "process_resident_memory_bytes", byLabel("pod"))
		for _, v := range rss {
			out.PeakRSSBytes = max(out.PeakRSSBytes, v)
		}
		done := sumBy(samples, "controller_runtime_reconcile_time_seconds_count", byLabel("controller"))[gameServerController]
		depth, found := sumBy(samples, "workqueue_depth", queueName)[gameServerController]
		if !found || depth > 0 || done < float64(s.N) {
			firstZero = time.Time{}
			return false
		}
		if firstZero.IsZero() {
			firstZero = time.Now()
			return false
		}
		return true
	})
	if err != nil {
		s.addError("restart: operator %s did not drain: %v (%v)", fresh.Name, err, lastErr)
		return
	}
	out.Drained = true
	out.DrainSeconds = firstZero.Sub(start).Seconds()
}

// podStates records restarts and termination reasons of the control plane.
func (b *bench) podStates(ctx context.Context, s *Step) {
	for _, comp := range []component{operatorComp, apiComp} {
		pods, err := b.c.pods(ctx, b.cfg.systemNamespace, comp)
		if err != nil {
			s.addError("pod state: %v", err)
			continue
		}
		for _, p := range pods {
			st := PodState{Pod: p.Name}
			for _, cs := range p.Status.ContainerStatuses {
				st.Restarts += cs.RestartCount
				if t := cs.LastTerminationState.Terminated; t != nil {
					st.LastReason = t.Reason
				}
			}
			if st.Restarts > 0 {
				s.addError("%s has restarted %d times (last: %s)", p.Name, st.Restarts, st.LastReason)
			}
			s.Pods = append(s.Pods, st)
		}
	}
}
