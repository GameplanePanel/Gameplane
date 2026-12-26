package addoninstall

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"

	"github.com/GameplanePanel/gameplane/addon"
)

const (
	testNamespace = "gameplane-system"
	testVersion   = "0.8.0"
	firstID       = "0123456789abcdef0123456789abcdef"
)

var testTime = time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)

type helmCall struct {
	addon  addon.Name
	action addon.Action
	values map[string]any
}

// fakeHelm records its calls; run, when set, decides how one ends.
type fakeHelm struct {
	calls chan helmCall
	run   func(ctx context.Context) error
}

func newFakeHelm() *fakeHelm { return &fakeHelm{calls: make(chan helmCall, 16)} }

func (h *fakeHelm) Apply(ctx context.Context, n addon.Name, action addon.Action, values map[string]any) error {
	h.calls <- helmCall{n, action, values}
	if h.run != nil {
		return h.run(ctx)
	}
	return nil
}

func configMap(name string, data map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace}, Data: data}
}

func record(n addon.Name, version string) *corev1.ConfigMap {
	return configMap(addon.RecordName(n), map[string]string{addon.KeyVersion: version, addon.KeySchema: addon.Schema})
}

func revision(n addon.Name, number int, status string, age time.Duration) *corev1.Secret {
	chart := addon.ChartName(n)
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name: "sh.helm.release.v1." + chart + ".v" + strconv.Itoa(number), Namespace: testNamespace,
		Labels:            map[string]string{"owner": "helm", "name": chart, "status": status, "version": strconv.Itoa(number)},
		CreationTimestamp: metav1.NewTime(testTime.Add(-age)),
	}}
}

func newInstaller(t *testing.T, helm Helm, objects ...runtime.Object) *Installer {
	t.Helper()
	scheme := metadatafake.NewTestScheme()
	if err := metav1.AddMetaToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	var releases []runtime.Object
	for _, object := range objects {
		if secret, ok := object.(*corev1.Secret); ok {
			releases = append(releases, &metav1.PartialObjectMetadata{
				TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
				ObjectMeta: secret.ObjectMeta,
			})
		}
	}
	return &Installer{
		Client: fake.NewClientset(objects...), Metadata: metadatafake.NewSimpleMetadataClient(scheme, releases...),
		Helm: helm, Namespace: testNamespace, Version: testVersion,
		Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return testTime },
	}
}

func requestEntry(t *testing.T, action addon.Action, settings addon.Settings, asked time.Time) string {
	t.Helper()
	return encode(t, addon.RunRequest{ID: firstID, Action: action, Settings: settings, RequestedBy: "admin", RequestedAt: asked})
}

func encode(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// pollOnce runs one poll to its end and returns the status of the add-on.
func pollOnce(t *testing.T, i *Installer, n addon.Name) addon.Run {
	t.Helper()
	if err := i.poll(t.Context()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	i.runs.Wait()
	return lastRun(t, i, n)
}

func lastRun(t *testing.T, i *Installer, n addon.Name) addon.Run {
	t.Helper()
	status, err := i.configMap(t.Context(), addon.StatusConfigMap)
	if err != nil {
		t.Fatal(err)
	}
	var run addon.Run
	if data := status.Data[string(n)]; data != "" {
		if err := json.Unmarshal([]byte(data), &run); err != nil {
			t.Fatal(err)
		}
	}
	return run
}

func TestInstall(t *testing.T) {
	helm := newFakeHelm()
	i := newInstaller(t, helm,
		configMap(addon.RequestConfigMap, map[string]string{"sftp": requestEntry(t, addon.ActionInstall, addon.Settings{addon.SettingServiceType: "NodePort"}, testTime)}),
		configMap(addon.StatusConfigMap, nil))

	run := pollOnce(t, i, addon.SFTP)
	if run.State != addon.RunSucceeded || run.ID != firstID || run.Version != testVersion || run.RequestedBy != "admin" || run.FinishedAt == nil {
		t.Fatalf("run = %+v", run)
	}
	call := <-helm.calls
	if call.addon != addon.SFTP || call.action != addon.ActionInstall || call.values["serviceType"] != "NodePort" {
		t.Fatalf("helm call = %+v", call)
	}

	// The finished request stays in the ConfigMap and must not run again.
	pollOnce(t, i, addon.SFTP)
	if len(helm.calls) != 0 {
		t.Fatal("a finished request ran twice")
	}
}

func TestRequestsRefused(t *testing.T) {
	flux := record(addon.SFTP, "0.7.0")
	flux.Labels = map[string]string{fluxLabel: "gameplane-sftp"}
	argo := record(addon.SFTP, "0.7.0")
	argo.Annotations = map[string]string{"argocd.argoproj.io/tracking-id": "gameplane-sftp:/ConfigMap:x"}

	tests := []struct {
		name    string
		entry   string
		objects []runtime.Object
		want    string
	}{
		{"free Helm value", requestEntry(t, addon.ActionInstall, addon.Settings{"image.registry": "example.org"}, testTime), nil, "image.registry"},
		{"asked too long ago", requestEntry(t, addon.ActionInstall, nil, testTime.Add(-time.Hour)), nil, "ask again"},
		{"upgrade of a missing add-on", requestEntry(t, addon.ActionUpgrade, nil, testTime), nil, "not installed"},
		{"installed already", requestEntry(t, addon.ActionInstall, nil, testTime), []runtime.Object{record(addon.SFTP, testVersion), revision(addon.SFTP, 1, "deployed", time.Hour)}, "already installed"},
		{"newer than the panel", requestEntry(t, addon.ActionUpgrade, nil, testTime), []runtime.Object{record(addon.SFTP, "0.9.0"), revision(addon.SFTP, 1, "deployed", time.Hour)}, "newer than the panel"},
		{"Flux", requestEntry(t, addon.ActionUpgrade, nil, testTime), []runtime.Object{flux, revision(addon.SFTP, 1, "deployed", time.Hour)}, "Flux"},
		{"Argo CD", requestEntry(t, addon.ActionUpgrade, nil, testTime), []runtime.Object{argo}, "Argo CD"},
		{"applied by hand", requestEntry(t, addon.ActionUpgrade, nil, testTime), []runtime.Object{record(addon.SFTP, "0.7.0")}, "not installed with Helm"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			helm := newFakeHelm()
			objects := append([]runtime.Object{
				configMap(addon.RequestConfigMap, map[string]string{"sftp": tt.entry}), configMap(addon.StatusConfigMap, nil),
			}, tt.objects...)
			run := pollOnce(t, newInstaller(t, helm, objects...), addon.SFTP)
			if run.State != addon.RunFailed || !strings.Contains(run.Error, tt.want) {
				t.Fatalf("run = %+v, want a failure with %q", run, tt.want)
			}
			if len(helm.calls) != 0 {
				t.Fatal("helm ran for a refused request")
			}
		})
	}
}

func TestUpgradeAndFailure(t *testing.T) {
	helm := newFakeHelm()
	helm.run = func(context.Context) error { return errors.New("context deadline exceeded") }
	i := newInstaller(t, helm,
		configMap(addon.RequestConfigMap, map[string]string{"sftp": requestEntry(t, addon.ActionUpgrade, nil, testTime)}),
		configMap(addon.StatusConfigMap, nil), record(addon.SFTP, "0.7.0"), revision(addon.SFTP, 2, "deployed", time.Hour), revision(addon.SFTP, 1, "superseded", 2*time.Hour))
	run := pollOnce(t, i, addon.SFTP)
	if run.State != addon.RunFailed || run.Error != "context deadline exceeded" {
		t.Fatalf("run = %+v", run)
	}
	if call := <-helm.calls; call.action != addon.ActionUpgrade || call.values != nil {
		t.Fatalf("helm call = %+v", call)
	}
}

// A run cut off by a restart goes on, and the revision Helm left locked goes.
func TestInterruptedRun(t *testing.T) {
	running := addon.Run{ID: firstID, Action: addon.ActionInstall, State: addon.RunRunning, StartedAt: testTime.Add(-time.Hour), Attempts: 1}
	entry := requestEntry(t, addon.ActionInstall, nil, testTime.Add(-time.Hour))
	helm := newFakeHelm()
	i := newInstaller(t, helm,
		configMap(addon.RequestConfigMap, map[string]string{"sftp": entry}),
		configMap(addon.StatusConfigMap, map[string]string{"sftp": encode(t, running)}),
		revision(addon.SFTP, 1, "pending-install", time.Second))
	run := pollOnce(t, i, addon.SFTP)
	if run.State != addon.RunSucceeded || run.Attempts != 2 || !run.StartedAt.Equal(running.StartedAt) {
		t.Fatalf("run = %+v", run)
	}
	secrets, err := i.Client.CoreV1().Secrets(testNamespace).List(t.Context(), metav1.ListOptions{})
	if err != nil || len(secrets.Items) != 0 {
		t.Fatalf("unfinished revision kept: %v, %v", secrets, err)
	}

	running.Attempts = maxAttempts
	helm = newFakeHelm()
	i = newInstaller(t, helm,
		configMap(addon.RequestConfigMap, map[string]string{"sftp": entry}),
		configMap(addon.StatusConfigMap, map[string]string{"sftp": encode(t, running)}))
	if run := pollOnce(t, i, addon.SFTP); run.State != addon.RunFailed || len(helm.calls) != 0 {
		t.Fatalf("run after %d attempts = %+v", maxAttempts, run)
	}
}

// Someone's own helm command may be at work: only an old lock is removed.
func TestForeignLock(t *testing.T) {
	for name, tt := range map[string]struct {
		age  time.Duration
		kept int
	}{"fresh": {time.Minute, 1}, "abandoned": {time.Hour, 0}} {
		t.Run(name, func(t *testing.T) {
			i := newInstaller(t, newFakeHelm(),
				configMap(addon.RequestConfigMap, map[string]string{"sftp": requestEntry(t, addon.ActionInstall, nil, testTime)}),
				configMap(addon.StatusConfigMap, nil), revision(addon.SFTP, 1, "pending-install", tt.age))
			pollOnce(t, i, addon.SFTP)
			secrets, err := i.Client.CoreV1().Secrets(testNamespace).List(t.Context(), metav1.ListOptions{})
			if err != nil || len(secrets.Items) != tt.kept {
				t.Fatalf("%d revisions kept (%v), want %d", len(secrets.Items), err, tt.kept)
			}
		})
	}
}

// One run per add-on at a time, and a stop leaves the run to the next start.
func TestOneRunAndStop(t *testing.T) {
	helm := newFakeHelm()
	helm.run = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	i := newInstaller(t, helm,
		configMap(addon.RequestConfigMap, map[string]string{"sftp": requestEntry(t, addon.ActionInstall, nil, testTime)}),
		configMap(addon.StatusConfigMap, nil))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := i.poll(ctx); err != nil {
		t.Fatal(err)
	}
	<-helm.calls
	if err := i.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if len(helm.calls) != 0 {
		t.Fatal("a second run started beside the first")
	}
	cancel()
	i.runs.Wait()
	if run := lastRun(t, i, addon.SFTP); run.State != addon.RunRunning {
		t.Fatalf("state after a stop = %q, want running", run.State)
	}
}

func TestReport(t *testing.T) {
	i := newInstaller(t, newFakeHelm(), configMap(addon.RequestConfigMap, nil), configMap(addon.StatusConfigMap, nil),
		record(addon.DNS, testVersion), revision(addon.DNS, 3, "deployed", time.Hour), revision(addon.DNS, 10, "failed", time.Minute))
	ctx, cancel := context.WithCancel(t.Context())
	cancelled := make(chan struct{})
	go func() { i.Run(ctx); close(cancelled) }()
	deadline := time.Now().Add(10 * time.Second)
	var status addon.InstallerStatus
	for status.Version == "" && time.Now().Before(deadline) {
		cm, err := i.configMap(t.Context(), addon.StatusConfigMap)
		if err != nil {
			t.Fatal(err)
		}
		if data := cm.Data[addon.KeyInstaller]; data != "" {
			if err := json.Unmarshal([]byte(data), &status); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-cancelled
	want := addon.Observed{Installed: true, Version: testVersion, Manager: addon.ManagerHelm}
	if status.Version != testVersion || status.Addons[addon.DNS] != want || status.Addons[addon.SFTP].Installed {
		t.Fatalf("status = %+v", status)
	}
}

func TestCheckCharts(t *testing.T) {
	dir := t.TempDir()
	if err := CheckCharts(dir); err == nil {
		t.Fatal("an empty folder passed")
	}
	for _, n := range addon.Names() {
		if err := os.WriteFile(ChartFile(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckCharts(dir); err != nil {
		t.Fatal(err)
	}
}

// cliWith returns a CLI that finds a shell script as its helm.
func cliWith(t *testing.T, script string) CLI {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "helm"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return CLI{ChartsDir: "/charts", Namespace: testNamespace}
}

func TestCLI(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	cli := cliWith(t, `{ echo "$@"; cat; } > "$OUT"`)
	if err := cli.Apply(t.Context(), addon.SFTP, addon.ActionInstall, map[string]any{"serviceType": "NodePort"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := "upgrade gameplane-sftp /charts/gameplane-sftp.tgz --namespace gameplane-system --wait --timeout 5m0s --install --reset-values --values -\n{\"serviceType\":\"NodePort\"}"
	if string(data) != want {
		t.Fatalf("helm got %q, want %q", data, want)
	}
	if err := cli.Apply(t.Context(), addon.SFTP, addon.ActionUpgrade, nil); err != nil {
		t.Fatal(err)
	}
	if data, err = os.ReadFile(out); err != nil || !strings.Contains(string(data), "--reset-then-reuse-values") || strings.Contains(string(data), "--install") {
		t.Fatalf("upgrade got %q, %v", data, err)
	}
}

func TestCLIErrors(t *testing.T) {
	err := cliWith(t, `echo "level=WARN msg=old" >&2; echo "Error: UPGRADE FAILED: not ready" >&2; exit 1`).Apply(t.Context(), addon.SFTP, addon.ActionInstall, nil)
	if err == nil || err.Error() != "UPGRADE FAILED: not ready" {
		t.Fatalf("error = %v", err)
	}
	if err := cliWith(t, `exit 3`).Apply(t.Context(), addon.SFTP, addon.ActionInstall, nil); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("silent failure = %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := cliWith(t, `exec sleep 30`).Apply(ctx, addon.SFTP, addon.ActionInstall, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stopped run = %v", err)
	}
	if got := helmReason("Error: " + strings.Repeat("x", 2*maxErrorBytes)); len(got) > maxErrorBytes+len("…") {
		t.Fatalf("reason has %d bytes", len(got))
	}
}
