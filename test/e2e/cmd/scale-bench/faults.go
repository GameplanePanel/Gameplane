package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

const (
	apiServerRestarts = 2
	// Long enough for an operator that is waiting to be restarted.
	faultTimeout = 10 * time.Minute
	// settleHold is how long everything must stay healthy to count as settled.
	settleHold = time.Minute
	killerName = "scale-bench-restart-apiserver"
)

// Fault is one deliberate restart and how the panel came back from it.
type Fault struct {
	Name             string  `json:"name"`
	DashboardSeconds float64 `json:"dashboardSeconds"` // until list and live log worked again
	SettledSeconds   float64 `json:"settledSeconds"`   // until every server was Running and no work was queued
	CreateSeconds    float64 `json:"createSeconds"`    // a new server afterwards
	// RevivedPods counts simulated pods whose fake node missed its heartbeat
	// during the outage. Nothing marks such a pod ready again, so the tool does.
	RevivedPods int `json:"revivedPods,omitempty"`
	// Restarted names the Gameplane processes that did not survive it.
	Restarted []string `json:"restarted,omitempty"`
	Problems  []string `json:"problems,omitempty"`
}

func (f *Fault) problem(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	f.Problems = append(f.Problems, msg)
	progress("%s problem: %s", f.Name, msg)
}

// faults restarts the Kubernetes API server, the Gameplane API and the
// operator in turn, each under load.
func (b *bench) faults(ctx context.Context) error {
	k := b.result.Soak
	for i := range apiServerRestarts {
		b.fault(ctx, fmt.Sprintf("Kubernetes API server restart %d", i+1), b.restartAPIServer)
	}
	// A process that kept running must return to its idle readings.
	if len(k.Checkpoints) > 0 && len(k.Faults) > 0 {
		before := k.Checkpoints[len(k.Checkpoints)-1]
		last := &k.Faults[len(k.Faults)-1]
		cp, err := b.checkpoint(ctx, before.Cycle+1)
		if err != nil {
			last.problem("%v", err)
		} else {
			for _, p := range append(raised(before, cp), b.serverProblems(ctx)...) {
				last.problem("%s", p)
			}
		}
	}
	b.fault(ctx, "Gameplane API restart", func(ctx context.Context) error { return b.replacePod(ctx, apiComp) })
	b.fault(ctx, "Operator restart", func(ctx context.Context) error { return b.replacePod(ctx, operatorComp) })
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("interrupted during restarts: %w", err)
	}
	return nil
}

// raised lists the readings of processes that kept running which are above
// the last idle ones.
func raised(before, after Checkpoint) []string {
	var out []string
	for name, v := range after.Values {
		old, ok := before.Values[name]
		process, _, _ := strings.Cut(name, " ")
		if !ok || strings.HasPrefix(name, objectsPrefix) || before.Starts[process] != after.Starts[process] {
			continue
		}
		l := limitFor(name)
		if v-old > max(l.Absolute, l.Share*old) {
			out = append(out, fmt.Sprintf("%s rose from %s to %s", name, f1(old), f1(v)))
		}
	}
	slices.Sort(out)
	return out
}

func (b *bench) fault(ctx context.Context, name string, inject func(context.Context) error) {
	if ctx.Err() != nil {
		return
	}
	k := b.result.Soak
	k.Faults = append(k.Faults, Fault{Name: name})
	f := &k.Faults[len(k.Faults)-1]
	defer b.save()
	progress("%s", name)
	// Errors of this load are expected; it is there so that connections break.
	stopLoad := startLoad(ctx, b.viewers, newRecorder(0), b.cfg.namespace, b.cfg.soakServers)
	defer stopLoad()
	stopSessions := b.startSessions(ctx, newSessionCounter())
	defer stopSessions()
	if !pause(ctx, 20*time.Second) {
		return
	}
	limit, cancel := context.WithTimeout(ctx, faultTimeout)
	defer cancel()
	_, startsBefore, err := b.readOnce(limit)
	if err != nil {
		f.problem("not healthy before the restart: %s", firstLine(err))
		return
	}
	start := time.Now()
	if err := inject(limit); err != nil {
		f.problem("%v", err)
		return
	}
	last := "never answered"
	if err := waitFor(limit, 500*time.Millisecond, func() bool { return b.dashboardWorks(limit, &last) }); err != nil {
		f.problem("dashboard did not come back: %s", last)
		return
	}
	f.DashboardSeconds = time.Since(start).Seconds()
	// What the tool sees may be from before the outage, and an operator that
	// lost its lease exits a little later. So the calm has to last.
	var calmSince time.Time
	var startsAfter map[string]float64
	calm := func() bool {
		revived, err := b.c.reviveFakePods(limit)
		f.RevivedPods += revived
		switch {
		case err != nil:
			last = firstLine(err)
			return false
		case revived > 0:
			last = "simulated pods were unready"
			return false
		case !b.settled(limit, &last):
			return false
		}
		_, starts, err := b.readOnce(limit)
		if err != nil {
			last = firstLine(err)
			return false
		}
		startsAfter = starts
		return true
	}
	if err := waitFor(limit, 2*time.Second, func() bool {
		if !calm() {
			calmSince = time.Time{}
			return false
		}
		if calmSince.IsZero() {
			calmSince = time.Now()
		}
		return time.Since(calmSince) >= settleHold
	}); err != nil {
		f.problem("did not settle: %s", last)
		return
	}
	f.SettledSeconds = calmSince.Sub(start).Seconds()
	f.Restarted = restarted(Checkpoint{Starts: startsBefore}, Checkpoint{Starts: startsAfter})
	id := fmt.Sprintf("x%04d", b.extra)
	b.extra++
	created, _, err := b.singleOp(ctx, id, "sb-"+id)
	f.CreateSeconds = created.Seconds()
	if err != nil {
		f.problem("a new server afterwards: %s", firstLine(err))
	}
}

// dashboardWorks checks the server list and one console with the same session.
func (b *bench) dashboardWorks(ctx context.Context, last *string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	status, body, _, err := b.admin.do(ctx, http.MethodGet, "/fleet/servers", nil)
	if err != nil {
		*last = firstLine(err)
		return false
	}
	if status != http.StatusOK {
		*last = fmt.Sprintf("server list: status %d", status)
		return false
	}
	rec := newRecorder(b.cfg.soakServers + b.cfg.realServers)
	rec.checkFleet(body)
	if rec.fleet.Partial || rec.fleet.MinItems < rec.fleet.Expected {
		*last = fmt.Sprintf("server list: %d of %d servers", rec.fleet.MinItems, rec.fleet.Expected)
		return false
	}
	if err := b.admin.logSession(ctx, realServerName(0), b.cfg.namespace, false); err != nil {
		*last = firstLine(err)
		return false
	}
	return true
}

// settled reports whether all servers are Running and the operator is idle.
func (b *bench) settled(ctx context.Context, last *string) bool {
	if stuck := b.tr.stuckReasons(); len(stuck) > 0 {
		*last = fmt.Sprintf("servers not Running: %v", stuck)
		return false
	}
	samples, err := b.c.scrapeComponent(ctx, b.cfg.systemNamespace, operatorComp)
	if err != nil {
		*last = firstLine(err)
		return false
	}
	done := sumBy(samples, "controller_runtime_reconcile_time_seconds_count", byLabel("controller"))[gameServerController]
	depth := sumBy(samples, "workqueue_depth", queueName)[gameServerController]
	if depth > 0 || done < float64(b.cfg.soakServers) {
		*last = fmt.Sprintf("operator has %.0f servers queued after %.0f passes", depth, done)
		return false
	}
	return true
}

// replacePod deletes the component's pods and waits for a new ready one.
func (b *bench) replacePod(ctx context.Context, comp component) error {
	ns := b.cfg.systemNamespace
	old, err := b.c.pods(ctx, ns, comp)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, p := range old {
		seen[string(p.UID)] = true
		if err := b.c.kube.CoreV1().Pods(ns).Delete(ctx, p.Name, metav1.DeleteOptions{}); ignoreNotFound(err) != nil {
			return fmt.Errorf("delete %s: %w", p.Name, err)
		}
	}
	if err := waitFor(ctx, 500*time.Millisecond, func() bool {
		pods, err := b.c.pods(ctx, ns, comp)
		return err == nil && slices.ContainsFunc(pods, func(p corev1.Pod) bool { return !seen[string(p.UID)] && podReady(&p) })
	}); err != nil {
		return fmt.Errorf("no new ready %s pod: %w", comp.name, err)
	}
	return nil
}

func (b *bench) apiServerStart(ctx context.Context) (float64, error) {
	samples, err := b.c.scrapeAPIServer(ctx)
	if err != nil {
		return 0, err
	}
	for _, s := range samples {
		if s.Name == "process_start_time_seconds" {
			return s.Value, nil
		}
	}
	return 0, errors.New("the API server does not report its start time")
}

// restartAPIServer kills the kube-apiserver process, as a crash would, from a
// pod that shares the control plane node's process list; the kubelet starts it
// again.
func (b *bench) restartAPIServer(ctx context.Context) error {
	before, err := b.apiServerStart(ctx)
	if err != nil {
		return err
	}
	pods := b.c.kube.CoreV1().Pods(metav1.NamespaceSystem)
	remove := func(ctx context.Context) error {
		return ignoreNotFound(pods.Delete(ctx, killerName, metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](0)}))
	}
	if err := remove(ctx); err != nil {
		return fmt.Errorf("remove old %s: %w", killerName, err)
	}
	_, err = pods.Create(ctx, &corev1.Pod{
		ObjectMeta: benchMeta(killerName),
		Spec: corev1.PodSpec{
			HostPID:       true,
			RestartPolicy: corev1.RestartPolicyNever,
			NodeSelector:  map[string]string{"node-role.kubernetes.io/control-plane": ""},
			Tolerations:   []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			Containers: []corev1.Container{{
				Name: "kill", Image: "busybox:1.36", Command: []string{"pkill", "-KILL", "-x", "kube-apiserver"},
			}},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("create %s: %w", killerName, err)
	}
	if err := waitFor(ctx, 500*time.Millisecond, func() bool {
		now, err := b.apiServerStart(ctx)
		return err == nil && now != before
	}); err != nil {
		return fmt.Errorf("the API server did not restart: %w", err)
	}
	var removeErr error
	if err := waitFor(ctx, time.Second, func() bool {
		removeErr = remove(ctx)
		return removeErr == nil
	}); err != nil {
		return fmt.Errorf("remove %s: %w", killerName, errors.Join(err, removeErr))
	}
	return nil
}

// reviveFakePods marks simulated pods ready again. The node controller marks
// them unready when a fake node's heartbeat is late, and unlike a kubelet
// nothing sets them back.
func (c *cluster) reviveFakePods(ctx context.Context) (int, error) {
	pods, err := c.kube.CoreV1().Pods(c.namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return 0, fmt.Errorf("list pods: %w", err)
	}
	revived := 0
	for i := range pods.Items {
		p := &pods.Items[i]
		if !strings.HasPrefix(p.Spec.NodeName, fixtureName+"-node-") || p.DeletionTimestamp != nil {
			continue
		}
		at := slices.IndexFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
			return c.Type == corev1.PodReady && c.Status == corev1.ConditionFalse
		})
		if at < 0 {
			continue
		}
		p.Status.Conditions[at].Status = corev1.ConditionTrue
		p.Status.Conditions[at].LastTransitionTime = metav1.Now()
		if _, err := c.kube.CoreV1().Pods(c.namespace).UpdateStatus(ctx, p, metav1.UpdateOptions{}); err != nil {
			return revived, fmt.Errorf("mark %s ready: %w", p.Name, err)
		}
		revived++
	}
	return revived, nil
}
