package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/pki"
)

type component struct {
	name, selector string
	port           int
	role           pki.Role
}

var (
	operatorComp = component{"operator", "app.kubernetes.io/name=gameplane-operator", 8080, pki.RoleOperator}
	apiComp      = component{"api", "app.kubernetes.io/name=gameplane-api", 9090, pki.RoleAPI}
)

// metrics is the metrics port of one of the component's Pods.
func (comp component) metrics(namespace, pod string) metricsPod {
	return metricsPod{
		namespace: namespace, name: pod, port: comp.port,
		serverName: fmt.Sprintf("gameplane-%s.%s.svc", comp.name, namespace), expect: pki.Expect{Role: comp.role},
	}
}

var keptPrefixes = []string{
	"process_", "go_goroutines", "go_memstats_heap_inuse_bytes", "controller_runtime_reconcile", "workqueue_",
	"rest_client_requests_total", "apiserver_request_total", "apiserver_storage_objects",
	"apiserver_resource_objects",
}

func keepMetric(name string) bool {
	for _, p := range keptPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func (c *cluster) pods(ctx context.Context, namespace string, comp component) ([]corev1.Pod, error) {
	list, err := c.kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: comp.selector})
	if err != nil {
		return nil, fmt.Errorf("list %s pods: %w", comp.name, err)
	}
	return list.Items, nil
}

func (c *cluster) scrapePod(ctx context.Context, pod metricsPod) ([]Sample, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	data, err := c.metricsPage(ctx, pod)
	if err != nil {
		return nil, fmt.Errorf("scrape %s: %w", pod.name, err)
	}
	return parseMetrics(data, keepMetric)
}

// scrapeComponent merges the metrics of all ready pods, tagging each series
// with its pod.
func (c *cluster) scrapeComponent(ctx context.Context, namespace string, comp component) ([]Sample, error) {
	pods, err := c.pods(ctx, namespace, comp)
	if err != nil {
		return nil, err
	}
	var out []Sample
	var errs []error
	for i := range pods {
		if !podReady(&pods[i]) {
			continue
		}
		samples, err := c.scrapePod(ctx, comp.metrics(namespace, pods[i].Name))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, s := range samples {
			s.Labels["pod"] = pods[i].Name
			out = append(out, s)
		}
	}
	if len(out) == 0 && len(errs) == 0 {
		errs = append(errs, fmt.Errorf("no ready %s pod", comp.name))
	}
	return out, errors.Join(errs...)
}

func (c *cluster) scrapeAPIServer(ctx context.Context) ([]Sample, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	data, err := c.kube.Discovery().RESTClient().Get().AbsPath("/metrics").DoRaw(ctx)
	if err != nil {
		return nil, fmt.Errorf("scrape apiserver: %w", err)
	}
	return parseMetrics(data, keepMetric)
}

// series is the successful scrapes of one target.
type series struct {
	scrapes     [][]Sample
	first, last time.Time
	failures    int
	lastErr     string
}

func (s *series) add(samples []Sample, err error) {
	if err != nil {
		s.failures++
		s.lastErr = err.Error()
		return
	}
	if len(s.scrapes) == 0 {
		s.first = time.Now()
	}
	s.last = time.Now()
	s.scrapes = append(s.scrapes, samples)
}

func (s *series) elapsed() float64 { return s.last.Sub(s.first).Seconds() }

type windowData struct{ operator, api, apiserver series }

func (c *cluster) scrapeAll(ctx context.Context, namespace string, w *windowData) {
	op, err := c.scrapeComponent(ctx, namespace, operatorComp)
	w.operator.add(op, err)
	api, err := c.scrapeComponent(ctx, namespace, apiComp)
	w.api.add(api, err)
	as, err := c.scrapeAPIServer(ctx)
	w.apiserver.add(as, err)
}

// collectWindow scrapes at the start, every 10s and when done closes.
func (c *cluster) collectWindow(ctx context.Context, namespace string, done <-chan struct{}) windowData {
	var w windowData
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		c.scrapeAll(ctx, namespace, &w)
		select {
		case <-ctx.Done():
			return w
		case <-done:
			c.scrapeAll(ctx, namespace, &w)
			return w
		case <-tick.C:
		}
	}
}
