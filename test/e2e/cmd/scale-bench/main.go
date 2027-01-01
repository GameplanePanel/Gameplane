// Command scale-bench measures how the Gameplane operator, API and the
// kube-apiserver behave as the number of GameServers grows, or, with --soak,
// over hours at one size. It is a load test for disposable clusters; see
// README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

func progress(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// After the first signal restore the default, so a second one kills.
	context.AfterFunc(ctx, stop)
	err := run(ctx, os.Args[1:])
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		progress("error: %v", err)
		os.Exit(1)
	}
}

func connect(cfg config) (*cluster, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if cfg.kubeconfig != "" {
		rules.ExplicitPath = cfg.kubeconfig
	}
	rc, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules,
		&clientcmd.ConfigOverrides{CurrentContext: cfg.kubeContext}).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load context %s: %w", cfg.kubeContext, err)
	}
	// No client-side throttling: creates are paced by --bringup-qps.
	rc.QPS = -1
	kube, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, fmt.Errorf("kube client: %w", err)
	}
	dyn, err := dynamic.NewForConfig(rc)
	if err != nil {
		return nil, fmt.Errorf("dynamic client: %w", err)
	}
	return &cluster{kube: kube, dyn: dyn, rest: rc, namespace: cfg.namespace, monitoring: monitoringClient{namespace: cfg.systemNamespace}}, nil
}

func run(ctx context.Context, args []string) error {
	cfg, err := parseFlags(args, os.Stderr)
	if err != nil {
		return err
	}
	c, err := connect(cfg)
	if err != nil {
		return err
	}
	b := &bench{cfg: cfg, c: c, tr: newTracker(), result: &Result{
		Label: cfg.label, Date: time.Now().UTC(), Args: redactArgs(args),
	}}
	watchCtx, stopWatch := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWatch()
	b.hb = newHeartbeats(watchCtx, c.dyn, cfg.namespace)
	b.tr.onPod = b.hb.set
	if err := b.tr.start(watchCtx, c); err != nil {
		return fmt.Errorf("watch: %w", err)
	}
	if cfg.apiURL != "" && cfg.adminUser != "" && cfg.adminPassFile != "" {
		if b.admin, err = adminSession(ctx, cfg); err != nil {
			return err
		}
	}
	if cfg.cleanupOnly {
		return b.teardown(ctx)
	}
	existing, err := c.listServers(ctx)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return fmt.Errorf("%d benchmark GameServers already exist; run --cleanup-only first", len(existing))
	}
	measure := b.measure
	if cfg.soak > 0 {
		measure = b.runSoak
	}
	runErr := measure(ctx)
	if runErr != nil {
		progress("measuring stopped: %s", firstLine(runErr))
		b.result.Errors = append(b.result.Errors, firstLine(runErr))
	}
	b.save()
	var cleanErr error
	if !cfg.keep {
		// Clean up even after Ctrl-C.
		if cleanErr = b.teardown(context.WithoutCancel(ctx)); cleanErr != nil {
			b.result.Errors = append(b.result.Errors, "teardown: "+cleanErr.Error())
		}
		if cleanErr == nil && b.result.Soak != nil && ctx.Err() == nil {
			b.checkLeftovers(ctx)
		}
		b.save()
	}
	stopWatch()
	b.hb.wg.Wait()
	progress("results in %s", cfg.out)
	for _, s := range b.result.Steps {
		if s.status() != "ok" {
			runErr = errors.Join(runErr, fmt.Errorf("step N=%d: %s", s.N, s.status()))
		}
	}
	if k := b.result.Soak; k != nil {
		if n := len(k.problems()); n > 0 {
			runErr = errors.Join(runErr, fmt.Errorf("stability test: %d problems", n))
		}
	}
	return errors.Join(runErr, cleanErr)
}

// measure runs all steps, saving after each one.
func (b *bench) measure(ctx context.Context) error {
	b.describe(ctx)
	if err := b.c.ensureBase(ctx); err != nil {
		return err
	}
	var err error
	// Sessions are made once and reused: logins are rate limited.
	if b.viewers, err = createViewers(ctx, b.admin, b.cfg.apiURL, b.cfg.viewers); err != nil {
		return err
	}
	prev := 0
	for _, n := range b.cfg.steps {
		b.result.Steps = append(b.result.Steps, Step{N: n})
		s := &b.result.Steps[len(b.result.Steps)-1]
		if err := b.bringUp(ctx, prev, s); err != nil {
			s.Failed = true
			b.podStates(context.WithoutCancel(ctx), s)
			return fmt.Errorf("bring-up to N=%d: %w", n, err)
		}
		b.save()
		stop, finished := b.steady(ctx, s)
		if !finished {
			stop()
			s.Failed = true
			return fmt.Errorf("interrupted at N=%d: %w", n, ctx.Err())
		}
		b.save()
		b.singleOps(ctx, s)
		stop()
		b.save()
		if !b.cfg.skipRestart {
			b.restartOperator(ctx, s)
		}
		b.podStates(ctx, s)
		b.save()
		if err := ctx.Err(); err != nil {
			s.Failed = true
			return fmt.Errorf("interrupted at N=%d: %w", n, err)
		}
		prev = n
	}
	return nil
}

// teardown deletes every fixture, timing the server deletion.
func (b *bench) teardown(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.stepTimeout)
	defer cancel()
	names, err := b.c.listServers(ctx)
	if err != nil {
		return err
	}
	progress("deleting %d servers", len(names))
	start := time.Now()
	errs := []error{forEach(names, func(n string) error { return b.c.deleteServer(ctx, n) })}
	if err := waitFor(ctx, 500*time.Millisecond, func() bool { return b.tr.count() == 0 }); err != nil {
		errs = append(errs, fmt.Errorf("%d servers and pods still present: %w", b.tr.count(), err))
	} else if len(names) > 0 {
		took := time.Since(start).Seconds()
		b.result.Teardown = &Teardown{Servers: len(names), Seconds: took, ServersPerSecond: perSecond(float64(len(names)), took)}
	}
	errs = append(errs, b.c.deleteVolumes(ctx, "", ""), b.c.deleteBase(ctx))
	if b.admin != nil {
		errs = append(errs, deleteViewers(ctx, b.admin))
	}
	return errors.Join(errs...)
}

// describe records what is under test.
func (b *bench) describe(ctx context.Context) {
	note := func(what string, err error) {
		b.result.Errors = append(b.result.Errors, fmt.Sprintf("describe %s: %v", what, err))
	}
	if v, err := b.c.kube.Discovery().ServerVersion(); err != nil {
		note("version", err)
	} else {
		b.result.Kubernetes = v.GitVersion
	}
	if nodes, err := b.c.kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: "type!=kwok"}); err != nil {
		note("nodes", err)
	} else {
		for _, n := range nodes.Items {
			b.result.Nodes = append(b.result.Nodes, Node{Name: n.Name,
				CPU: n.Status.Capacity.Cpu().String(), Memory: n.Status.Capacity.Memory().String()})
		}
	}
	for _, name := range []string{"gameplane-operator", "gameplane-api"} {
		d, err := b.c.kube.AppsV1().Deployments(b.cfg.systemNamespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			note(name, err)
			continue
		}
		out := Deployment{Name: name, Replicas: d.Status.Replicas}
		if cs := d.Spec.Template.Spec.Containers; len(cs) > 0 {
			out.Image = cs[0].Image
			out.Limits = quantities(cs[0].Resources.Limits)
			out.Requests = quantities(cs[0].Resources.Requests)
		}
		b.result.Deployments = append(b.result.Deployments, out)
	}
}

func quantities(list corev1.ResourceList) map[string]string {
	out := map[string]string{}
	for k, v := range list {
		out[string(k)] = v.String()
	}
	return out
}
