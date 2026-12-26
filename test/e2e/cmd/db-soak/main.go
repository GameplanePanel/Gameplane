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
	metricsPKI  string
	namespace   string
	cluster     string
	username    string
	password    string
	result      string
	kubeconfig  string
	panelImage  string
	toolCommit  string
	exploratory bool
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
	fs.StringVar(&c.api, "api", "", "base URL of the panel's API inside the cluster, for example https://gameplane-api.gameplane-soak.svc")
	fs.IntVar(&c.metricsPort, "metrics-port", 9090, "metrics port of the API Pods")
	fs.StringVar(&c.metricsPKI, "metrics-pki", "/monitoring", "directory with the monitoring certificate the metrics port asks for (tls.crt, tls.key, ca.crt)")
	fs.StringVar(&c.namespace, "namespace", "", "namespace of the panel and its database")
	fs.StringVar(&c.cluster, "db-cluster", "gameplane-db", "name of the CloudNativePG Cluster")
	fs.StringVar(&c.username, "username", "admin", "administrator to sign in as; its password is read from "+passwordEnv)
	fs.StringVar(&c.result, "result", "db-soak-result", "ConfigMap that receives the result, rewritten every hour")
	fs.StringVar(&c.kubeconfig, "kubeconfig", "", "kubeconfig file; empty uses the Pod's service account")
	fs.StringVar(&c.panelImage, "panel-image", "", "image the API Pods must run, named by the tag of the tool's commit (repository:sha-<commit>)")
	fs.BoolVar(&c.exploratory, "exploratory", false, "accept a --panel-image that is not named by the tag of the tool's commit; the result then says that it is no proof of that commit")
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
	case !commitTag(c.panelImage, c.toolCommit) && !c.exploratory:
		return c, fmt.Errorf("--panel-image %s is not named by the tag of the tool's commit %s (repository:sha-<commit>): a digest or another tag does not say which commit it was built from. Test a panel with the tool of its own commit, or pass --exploratory for a run that is no proof", c.panelImage, c.toolCommit)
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
	case c.sampleEvery < time.Second:
		return c, errors.New("--sample-every must be at least 1s")
	case c.settle < 0:
		return c, errors.New("--settle must not be negative")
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

// commitTag reports whether image is named by the tag that the build of
// commit gives its images (sha-<short commit>), and by nothing else. Any
// other name does not say which commit the image was built from: another
// tag can be moved, and nothing in the cluster ties a digest to a commit.
// The tag itself could be moved too, so the result also names the digest the
// nodes resolved it to.
func commitTag(image, commit string) bool {
	at := strings.LastIndex(image, ":sha-")
	if at < 0 {
		return false
	}
	short := image[at+len(":sha-"):]
	if len(short) < 7 || !strings.HasPrefix(commit, short) {
		return false
	}
	for _, c := range short {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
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
