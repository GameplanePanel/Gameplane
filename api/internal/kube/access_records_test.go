package kube

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"
)

func TestAccessRecordsUseBoundedIndependentReads(t *testing.T) {
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/namespaces/staging/configmaps/pin" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Errorf("wrong method, scope or identity: %s %s", r.Method, r.URL.Path)
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"pin","namespace":"staging","resourceVersion":"%d"}}`, calls.Add(1))
	}))
	defer api.Close()
	cfg := &rest.Config{Host: api.URL, BearerToken: "fixture"}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	workload := c.Typed.CoreV1().RESTClient().GetRateLimiter()
	records := c.records.maps.(typedcorev1.CoreV1Interface).RESTClient().GetRateLimiter()
	if cfg.QPS != 0 || cfg.Burst != 0 || cfg.RateLimiter != nil || c.Config != cfg ||
		workload == records || records.QPS() != 200 || workload.QPS() != 30 || cap(c.records.slots) != 16 {
		t.Fatal("default snapshot budget is missing, unbounded, or shared with workload verification")
	}

	// A queued caller that loses its deadline must not issue a late read.
	for range cap(c.records.slots) {
		c.records.slots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.getAccessRecord(ctx, "staging", "pin"); !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatalf("queued caller reached the server: %v", err)
	}
	for range cap(c.records.slots) {
		<-c.records.slots
	}
	for _, rv := range []string{"1", "2"} {
		cm, err := c.getAccessRecord(t.Context(), "staging", "pin")
		if err != nil || cm.ResourceVersion != rv || len(c.records.slots) != 0 {
			t.Fatalf("stale or missing snapshot %s: %v", rv, err)
		}
	}
}

func TestExplicitKubernetesLimitsAlsoCoverAccessRecords(t *testing.T) {
	for _, cfg := range []*rest.Config{
		{QPS: 2, Burst: 3},
		{Burst: 2},
		{QPS: -1},
		{RateLimiter: flowcontrol.NewFakeAlwaysRateLimiter()},
	} {
		cfg.Host = "https://example.invalid"
		c, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if c.records.maps != c.Typed.CoreV1() {
			t.Fatalf("explicit client settings bypassed: qps=%g burst=%d", cfg.QPS, cfg.Burst)
		}
	}
}
