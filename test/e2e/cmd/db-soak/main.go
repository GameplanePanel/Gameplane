// Command db-soak holds a panel on the bundled PostgreSQL database under a
// steady load of sign-ins and writes for a day, stops the main copy of the
// database again and again, and reports whether a confirmed write was lost,
// whether requests fail more often as the hours pass, and whether the API
// leaks database connections (spec 055, FR-030). It runs inside the cluster,
// next to the panel; see README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// passwordEnv carries the administrator's password, so that it never shows in
// the Job's arguments.
const passwordEnv = "DB_SOAK_PASSWORD"

type config struct {
	api         string
	metricsPort int
	namespace   string
	cluster     string
	username    string
	password    string
	result      string
	kubeconfig  string
	panelImage  string
	toolCommit  string
	copies      int
	settle      time.Duration
	duration    time.Duration
	killEvery   time.Duration
	writeEvery  time.Duration
	loginEvery  time.Duration
	sampleEvery time.Duration
}

func progress(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s %s\n", time.Now().UTC().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
}

func parseFlags(args []string) (config, error) {
	var c config
	fs := flag.NewFlagSet("db-soak", flag.ContinueOnError)
	fs.StringVar(&c.api, "api", "", "base URL of the panel's API inside the cluster, for example http://gameplane-api.gameplane-soak.svc")
	fs.IntVar(&c.metricsPort, "metrics-port", 9090, "metrics port of the API Pods")
	fs.StringVar(&c.namespace, "namespace", "", "namespace of the panel and its database")
	fs.StringVar(&c.cluster, "db-cluster", "gameplane-db", "name of the CloudNativePG Cluster")
	fs.StringVar(&c.username, "username", "admin", "administrator to sign in as; its password is read from "+passwordEnv)
	fs.StringVar(&c.result, "result", "db-soak-result", "ConfigMap that receives the result, rewritten every hour")
	fs.StringVar(&c.kubeconfig, "kubeconfig", "", "kubeconfig file; empty uses the Pod's service account")
	fs.StringVar(&c.panelImage, "panel-image", "", "image the API Pods must run, with a digest (repository@sha256:...) or with the tag of one commit (repository:sha-<commit>)")
	fs.StringVar(&c.toolCommit, "tool-commit", "", "Gameplane commit this tool was built from; empty reads it from the build")
	fs.IntVar(&c.copies, "copies", 0, "database copies the run expects; 0 takes what the Cluster asks for")
	fs.DurationVar(&c.settle, "settle", 10*time.Minute, "how long to wait before the run for every copy, a confirming copy and the expected panel image")
	fs.DurationVar(&c.duration, "duration", 24*time.Hour, "length of the run")
	fs.DurationVar(&c.killEvery, "kill-every", 30*time.Minute, "time between two losses of the main database copy")
	fs.DurationVar(&c.writeEvery, "write-every", 5*time.Second, "time between two writes")
	fs.DurationVar(&c.loginEvery, "login-every", time.Minute, "time between two sign-ins")
	fs.DurationVar(&c.sampleEvery, "sample-every", time.Minute, "time between two readings of the API's database connections")
	if err := fs.Parse(args); err != nil {
		return c, fmt.Errorf("parse flags: %w", err)
	}
	c.password = os.Getenv(passwordEnv)
	if c.toolCommit == "" {
		c.toolCommit = builtFrom()
	}
	switch {
	case c.panelImage == "":
		return c, errors.New("--panel-image is required: the result must name the build it tested")
	case c.toolCommit == "":
		return c, errors.New("the commit of this tool is not known: build it in a Git checkout or pass --tool-commit")
	case !sameCommit(c.panelImage, c.toolCommit):
		return c, fmt.Errorf("the tool is of commit %s and --panel-image %s of another: test a panel with the tool of its own commit", c.toolCommit, c.panelImage)
	case c.api == "" || c.namespace == "":
		return c, errors.New("--api and --namespace are required")
	case c.password == "":
		return c, errors.New(passwordEnv + " is empty")
	case c.duration < c.killEvery || c.killEvery < 5*time.Minute:
		return c, errors.New("--kill-every must be at least 5m and no longer than --duration")
	case c.writeEvery < time.Second:
		// The API accepts one write a second from one address.
		return c, errors.New("--write-every must be at least 1s")
	case c.loginEvery < 30*time.Second:
		return c, errors.New("--login-every must be at least 30s, the sign-in limit of one account")
	}
	return c, nil
}

// builtFrom returns the commit the binary was built from, with "+changes"
// when the checkout had uncommitted changes, or "" when the build does not
// say.
func builtFrom() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var revision, modified string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		}
	}
	if revision != "" && modified == "true" {
		revision += "+changes"
	}
	return revision
}

// sameCommit reports whether an image named by the tag of one commit
// (sha-<short commit>) is of the commit of the tool. An image named in
// another way, such as by digest, cannot be compared and passes.
func sameCommit(image, commit string) bool {
	at := strings.LastIndex(image, ":sha-")
	if at < 0 || strings.Contains(image[at:], "@") {
		return true
	}
	short := image[at+len(":sha-"):]
	return len(short) >= 7 && strings.HasPrefix(commit, short)
}

func kubeClient(kubeconfig string) (kubernetes.Interface, error) {
	var (
		restConfig *rest.Config
		err        error
	)
	if kubeconfig == "" {
		restConfig, err = rest.InClusterConfig()
	} else {
		restConfig, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
	}
	if err != nil {
		return nil, fmt.Errorf("load the Kubernetes configuration: %w", err)
	}
	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("create the Kubernetes client: %w", err)
	}
	return client, nil
}

func run(ctx context.Context, args []string) error {
	cfg, err := parseFlags(args)
	if err != nil {
		return err
	}
	kube, err := kubeClient(cfg.kubeconfig)
	if err != nil {
		return err
	}
	s := newSoak(cfg, kube)
	res, err := s.run(ctx)
	if res != nil && !res.Started.IsZero() {
		fmt.Println(res.summary())
	}
	if err != nil {
		return err
	}
	if problems := res.problems(); len(problems) > 0 {
		return fmt.Errorf("the run found %d problem(s)", len(problems))
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "db-soak:", err)
		os.Exit(1)
	}
}
