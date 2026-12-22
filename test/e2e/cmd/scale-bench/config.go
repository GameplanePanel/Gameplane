package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

type config struct {
	kubeconfig, kubeContext          string
	namespace, systemNamespace       string
	apiURL, adminUser, adminPassFile string
	out, label                       string
	steps                            []int
	viewers, singleOps               int
	bringupQPS                       float64
	window, settle, stepTimeout      time.Duration
	cleanupOnly, keep, skipRestart   bool
}

// parseSteps parses "10,50,100": positive, strictly increasing.
func parseSteps(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return nil, fmt.Errorf("step %q: %w", part, err)
		}
		if n <= 0 || (len(out) > 0 && n <= out[len(out)-1]) {
			return nil, fmt.Errorf("steps must be positive and increasing, got %q", s)
		}
		out = append(out, n)
	}
	return out, nil
}

func parseFlags(args []string, errOut io.Writer) (config, error) {
	var c config
	var steps string
	fs := flag.NewFlagSet("scale-bench", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&c.kubeconfig, "kubeconfig", os.Getenv("KUBECONFIG"), "kubeconfig path")
	fs.StringVar(&c.kubeContext, "context", "", "kube context of a disposable cluster (required)")
	fs.StringVar(&steps, "steps", "10,50,100", "cumulative GameServer counts")
	fs.StringVar(&c.namespace, "namespace", "gameplane-games", "game namespace")
	fs.StringVar(&c.systemNamespace, "system-namespace", "gameplane-system", "control plane namespace")
	fs.StringVar(&c.apiURL, "api-url", "", "API base URL")
	fs.StringVar(&c.adminUser, "admin-user", "", "admin username")
	fs.StringVar(&c.adminPassFile, "admin-password-file", "", "file holding the admin password")
	fs.IntVar(&c.viewers, "viewers", 5, "simulated dashboard users")
	fs.DurationVar(&c.window, "window", 120*time.Second, "steady-state measurement window")
	fs.DurationVar(&c.settle, "settle", 60*time.Second, "wait before the window")
	fs.DurationVar(&c.stepTimeout, "step-timeout", 20*time.Minute, "bring-up and teardown timeout")
	fs.Float64Var(&c.bringupQPS, "bringup-qps", 20, "creates per second (0 = unthrottled)")
	fs.IntVar(&c.singleOps, "single-ops", 10, "single create/delete probes per step")
	fs.StringVar(&c.out, "out", "scale-bench-out", "output directory")
	fs.StringVar(&c.label, "label", "run", "name of the run")
	fs.BoolVar(&c.cleanupOnly, "cleanup-only", false, "delete all benchmark fixtures and exit")
	fs.BoolVar(&c.keep, "keep", false, "leave fixtures in place")
	fs.BoolVar(&c.skipRestart, "skip-restart", false, "do not restart the operator")
	if err := fs.Parse(args); err != nil {
		return c, fmt.Errorf("parse flags: %w", err)
	}
	if c.kubeContext == "" {
		return c, errors.New("--context is required: this is a load test for disposable clusters")
	}
	var err error
	if c.steps, err = parseSteps(steps); err != nil {
		return c, err
	}
	if c.viewers < 0 || c.singleOps < 0 || c.bringupQPS < 0 || c.window <= 0 || c.settle < 0 || c.stepTimeout <= 0 {
		return c, errors.New("counts and durations must not be negative; window and step-timeout must be positive")
	}
	if !c.cleanupOnly && (c.apiURL == "" || c.adminUser == "" || c.adminPassFile == "") {
		return c, errors.New("--api-url, --admin-user and --admin-password-file are required")
	}
	c.apiURL = strings.TrimRight(c.apiURL, "/")
	return c, nil
}
