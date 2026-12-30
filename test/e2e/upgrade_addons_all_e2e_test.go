//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// addonCase is one add-on as the tests that need all of them install it.
type addonCase struct {
	name        string // without the gameplane- prefix
	args        []string
	oldSettings []string
	workload    bool // runs at least one Deployment
	inMain      bool // rendered by the main chart, as before the split
}

func (a addonCase) release() string { return "gameplane-" + a.name }

// owner is the Helm release that the objects of the feature belong to.
func (a addonCase) owner() string {
	if a.inMain {
		return "gameplane"
	}
	return a.release()
}

// inMainChart is these features while the main release still renders them.
func inMainChart(addons []addonCase) []addonCase {
	moved := slices.Clone(addons)
	for i := range moved {
		moved[i].inMain = true
	}
	return moved
}

// allAddons lists the seven add-ons. receiverValues is a values file with what
// the e2e install gave the telemetry receiver.
func allAddons(receiverValues string) []addonCase {
	return []addonCase{
		{name: "telemetry-receiver", args: []string{"--values", receiverValues}, oldSettings: []string{"api.telemetry.receiver.enabled"}, workload: true},
		{name: "monitoring", args: []string{"--set-json",
			`serviceMonitors.scrapeNamespaceSelector={"matchLabels":{"kubernetes.io/metadata.name":"e2e-addons-prometheus"}}`},
			oldSettings: []string{"serviceMonitors.enabled", "prometheusRules.enabled", "grafanaDashboards.enabled"}},
		{name: "dns", args: []string{"--set", dnsLayerValues("e2e-addons")}, oldSettings: []string{"dns.enabled"}, workload: true},
		{name: "sftp", oldSettings: []string{"sftp.enabled"}, workload: true},
		{name: "audit-syslog-bridge", args: []string{"--set", "syslog.addr=e2e-addons-syslog.invalid:514"},
			oldSettings: []string{"api.audit.webhook.syslogBridge.enabled"}, workload: true},
		{name: "mcp-server", oldSettings: []string{"mcpServer.enabled"}, workload: true},
		{name: "node-diagnostics", oldSettings: []string{"capture.nodeDiagnostics.enabled"}},
	}
}

// keptObject is what must not change in an object that is handed over.
type keptObject struct {
	Metadata struct {
		UID               string            `json:"uid"`
		Annotations       map[string]string `json:"annotations"`
		DeletionTimestamp *metav1.Time      `json:"deletionTimestamp"`
	} `json:"metadata"`
	Data map[string]string `json:"data"`
	Spec struct {
		ClusterIP  string `json:"clusterIP"`
		VolumeName string `json:"volumeName"`
	} `json:"spec"`
}

// handedOver reads every object of the chart's hand-over list that exists, by
// the add-on it goes to. The key names the object; it never holds its data.
func (p *splitPanel) handedOver(t *testing.T) map[string]map[string]keptObject {
	t.Helper()
	controlPlane, err := p.env.Kubectl(t.Context(), "get", "configmap/gameplane-install", "--namespace", p.namespace,
		"--ignore-not-found", "-o", "jsonpath={.data.controlPlaneNamespace}")
	if err != nil {
		t.Fatalf("read the install record: %v\n%s", err, controlPlane)
	}
	if controlPlane = strings.TrimSpace(controlPlane); controlPlane == "" {
		// A release from before the split writes no record; this is its default.
		controlPlane = p.namespace + "-credentials"
	}
	list, err := os.Open(filepath.Join("..", "..", "charts", "gameplane", "files", "handover.list"))
	if err != nil {
		t.Fatalf("open the hand-over list: %v", err)
	}
	defer func() { _ = list.Close() }()
	names := strings.NewReplacer(
		"$controlPlaneNamespace", controlPlane,
		"$diagnosticsNamespace", "gameplane-diagnostics")
	found := map[string]map[string]keptObject{}
	lines := bufio.NewScanner(list)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) != 3 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		object := strings.ToLower(fields[0]) + "/" + names.Replace(fields[1])
		out, err := p.env.Kubectl(t.Context(), "get", object, "--namespace", p.namespace, "--ignore-not-found", "-o", "json")
		if err != nil {
			t.Fatalf("read %s: %v", object, err)
		}
		if strings.TrimSpace(out) == "" {
			continue
		}
		var kept keptObject
		if err := json.Unmarshal([]byte(out), &kept); err != nil {
			t.Fatalf("decode %s: %v", object, err)
		}
		if found[fields[2]] == nil {
			found[fields[2]] = map[string]keptObject{}
		}
		found[fields[2]][object] = kept
	}
	if err := lines.Err(); err != nil {
		t.Fatalf("read the hand-over list: %v", err)
	}
	return found
}

// requireHandedOver checks that every object of want is still the same object
// with the same content. Failures name objects only: some are Secrets.
func (p *splitPanel) requireHandedOver(t *testing.T, when string, want map[string]map[string]keptObject) {
	t.Helper()
	got := p.handedOver(t)
	for release, objects := range want {
		for name, before := range objects {
			after, ok := got[release][name]
			switch {
			case !ok:
				t.Fatalf("%s is gone %s", name, when)
			case after.Metadata.DeletionTimestamp != nil:
				t.Fatalf("%s is being deleted %s", name, when)
			case after.Metadata.UID != before.Metadata.UID:
				t.Fatalf("%s is another object %s", name, when)
			case !maps.Equal(after.Data, before.Data) || after.Spec != before.Spec:
				t.Fatalf("%s has other content %s", name, when)
			}
		}
	}
}

// addonRecords names the add-ons that have a presence record, sorted.
func (p *splitPanel) addonRecords(t *testing.T) []string {
	t.Helper()
	list, err := p.env.K8s.CoreV1().ConfigMaps(p.namespace).List(t.Context(), metav1.ListOptions{LabelSelector: "gameplane.local/addon"})
	if err != nil {
		t.Fatalf("list the presence records: %v", err)
	}
	var names []string
	for _, record := range list.Items {
		names = append(names, record.Labels["gameplane.local/addon"])
	}
	slices.Sort(names)
	return names
}

// requireAddons checks that exactly these add-ons are installed, each with its
// presence record, with its Deployments owned by the release that should own
// them, and with every Deployment of the namespace available.
func (p *splitPanel) requireAddons(t *testing.T, when string, want []addonCase) {
	t.Helper()
	var names []string
	for _, a := range want {
		names = append(names, a.name)
	}
	slices.Sort(names)
	if got := p.addonRecords(t); !slices.Equal(got, names) {
		t.Fatalf("presence records %s = %v, want %v", when, got, names)
	}
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		deployments, err := p.env.K8s.AppsV1().Deployments(p.namespace).List(t.Context(), metav1.ListOptions{})
		if err != nil {
			return false, err.Error()
		}
		type workload struct{ addon, owner string }
		available := map[workload]int{}
		for _, d := range deployments.Items {
			owner := d.Annotations["meta.helm.sh/release-name"]
			if d.Status.AvailableReplicas < 1 {
				return false, fmt.Sprintf("Deployment %s of %s has no available Pod %s", d.Name, owner, when)
			}
			available[workload{d.Labels["app.kubernetes.io/instance"], owner}]++
		}
		for _, a := range want {
			if a.workload && available[workload{a.release(), a.owner()}] == 0 {
				return false, fmt.Sprintf("%s runs no Deployment owned by the release %s %s", a.release(), a.owner(), when)
			}
		}
		return true, ""
	})
}

func (p *splitPanel) removeAddon(t *testing.T, a addonCase) {
	t.Helper()
	if out, err := p.helm("uninstall", a.release(), "--wait", "--timeout", "3m"); err != nil {
		t.Fatalf("helm uninstall %s: %v\n%s", a.release(), err, out)
	}
}

func (p *splitPanel) installAddon(t *testing.T, a addonCase) {
	t.Helper()
	args := append([]string{"install", a.release(), addonChartDir(a.release()), "--wait", "--timeout", "6m"}, a.args...)
	if out, err := p.helm(args...); err != nil {
		t.Fatalf("helm install %s: %v\n%s", a.release(), err, out)
	}
}

// chartWith is a copy of the main chart that renders the objects of these
// add-ons itself, as the main chart did before the split.
func (p *splitPanel) chartWith(t *testing.T, addons []addonCase) string {
	t.Helper()
	var manifests []string
	for _, a := range addons {
		chart := addonChartDir(a.release())
		if out, err := p.helm("dependency", "build", chart); err != nil {
			t.Fatalf("helm dependency build %s: %v\n%s", chart, err, out)
		}
		out, err := p.helm(append([]string{"template", a.release(), chart, "--dry-run=server"}, a.args...)...)
		if err != nil {
			t.Fatalf("render the objects of %s: %v\n%s", a.release(), err, out)
		}
		_, manifest, ok := strings.Cut(out, "---\n")
		if !ok {
			t.Fatalf("the render of %s holds no object:\n%s", a.release(), out)
		}
		manifests = append(manifests, manifest)
	}
	// Alerts and dashboards hold {{ }} of their own, so the objects are included as a file.
	legacy := p.legacyChart(`{{ .Files.Get "files/legacy-features.yaml" }}`)
	if err := os.WriteFile(filepath.Join(legacy, "files", "legacy-features.yaml"), []byte(strings.Join(manifests, "\n---\n")), 0o600); err != nil {
		t.Fatalf("write the legacy objects: %v", err)
	}
	return legacy
}

// giveBack runs the commands of the upgrade guide's "Going back" section that
// give the kept objects to the main release again, as they stand there.
func giveBack(t *testing.T) {
	t.Helper()
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "upgrades", "split-charts.md"))
	if err != nil {
		t.Fatalf("read the upgrade guide: %v", err)
	}
	_, section, ok := strings.Cut(string(doc), "\n## Going back\n")
	if !ok {
		t.Fatal("the upgrade guide has no section Going back")
	}
	kubeconfig, ran := bundledDBKubeconfig(t), 0
	for _, block := range regexp.MustCompile("(?s)```sh\n(.*?)```").FindAllStringSubmatch(section, -1) {
		if !strings.Contains(block[1], "meta.helm.sh/release-name=gameplane ") {
			continue
		}
		command := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", block[1])
		command.Env = append(os.Environ(), "KUBECONFIG="+kubeconfig)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("run the guide's commands: %v\n%s\n%s", err, block[1], out)
		}
		ran++
	}
	// The receiver, SFTP, the syslog bridge and DNS keep data in the namespace of the release.
	if ran != 4 {
		t.Fatalf("the guide has %d blocks that give objects back, want 4", ran)
	}
}

// movedMarker is the content the tests put into the kept places before a move.
const movedMarker = "written before the split"

// onReceiverVolume runs a shell command with the receiver's volume at /data,
// as the receiver's own user.
func onReceiverVolume(t *testing.T, name, command string) {
	t.Helper()
	pods := envInstance.K8s.CoreV1().Pods(addonsNamespace)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: addonsNamespace}, Spec: corev1.PodSpec{
		RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: ptr.To(false),
		SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To(int64(65532)), FSGroup: ptr.To(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
		Containers: []corev1.Container{{Name: "data", Image: "busybox:1.36", Command: []string{"sh", "-ec", command, name, movedMarker},
			VolumeMounts:    []corev1.VolumeMount{{Name: "data", MountPath: "/data"}},
			SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false), Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}}},
		Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: receiverVolume}}}},
	}}
	if _, err := pods.Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create Pod %s: %v", name, err)
	}
	t.Cleanup(func() { _ = pods.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		got, err := pods.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		if got.Status.Phase == corev1.PodFailed {
			t.Fatalf("Pod %s failed on the receiver's volume: %+v", name, got.Status.ContainerStatuses)
		}
		return got.Status.Phase == corev1.PodSucceeded, fmt.Sprintf("Pod %s is %s", name, got.Status.Phase)
	})
}

// TestAddon_UpgradeSplit_Everything moves an install that has all seven
// optional features on (spec 058 quickstart 2, FR-029). The bucket's release
// first renders all their objects itself, as it did before the split:
//
//   - one refusal names every old setting, and changes nothing;
//   - the upgrade keeps every object of the hand-over list, and the seven
//     add-ons take the same objects over, with what was stored in the
//     receiver's volume and the diagnostics namespace;
//   - the add-ons go in another order than they came, and each works alone
//     (FR-010): the others keep running, and the kept data stays;
//   - the way back of the upgrade guide (quickstart 7): its commands and an
//     upgrade to the older chart bring every feature back with the same data,
//     and the move works a second time from there.
//
// It is not parallel, so it runs before the bucket's other tests, which expect
// the telemetry receiver alone: that is how it leaves the cluster. No login.
func TestAddon_UpgradeSplit_Everything(t *testing.T) {
	ctx := t.Context()
	ensureMonitoringAddon(t)
	p := newSplitPanel(t, addonsNamespace, "gameplane")

	receiverValues, err := addonHelm(ctx, "get", "values", receiverRelease, "--namespace", addonsNamespace, "-o", "json")
	if err != nil {
		t.Fatalf("helm get values %s: %v\n%s", receiverRelease, err, receiverValues)
	}
	valuesFile := filepath.Join(t.TempDir(), "receiver-values.json")
	if err := os.WriteFile(valuesFile, []byte(receiverValues), 0o600); err != nil {
		t.Fatalf("write the receiver's values: %v", err)
	}
	addons := allAddons(valuesFile)

	// Start without add-ons: the kept volume belongs to the receiver's release,
	// and the main release has to create its own.
	p.removeAddon(t, addons[0])
	if out, err := envInstance.Kubectl(ctx, "delete", "pvc/"+receiverVolume, "--namespace", addonsNamespace, "--wait=true", "--timeout=2m"); err != nil {
		t.Fatalf("delete the receiver's volume: %v\n%s", err, out)
	}
	legacy := p.chartWith(t, addons)
	if out, err := p.helm("upgrade", p.release, legacy, "--reuse-values", "--wait", "--timeout", "8m"); err != nil {
		t.Fatalf("give the main release the objects of all features: %v\n%s", err, out)
	}
	p.requireAddons(t, "before the split", inMainChart(addons))
	onReceiverVolume(t, "e2e-addons-data-write", `printf %s "$1" > /data/e2e-marker`)
	diagnostics := envInstance.K8s.CoreV1().ConfigMaps("gameplane-diagnostics")
	if _, err := diagnostics.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "e2e-addons-marker"},
		Data: map[string]string{"marker": movedMarker}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("store data in the diagnostics namespace: %v", err)
	}
	kept := p.handedOver(t)
	for _, name := range []string{"telemetry-receiver", "dns", "sftp", "audit-syslog-bridge", "node-diagnostics"} {
		if len(kept["gameplane-"+name]) == 0 {
			t.Fatalf("the install has no data of %s to move", name)
		}
	}
	monitoring := monitoringObjects(t, addonsNamespace)
	revision := p.revision()

	var on []string
	for _, a := range addons {
		for _, setting := range a.oldSettings {
			on = append(on, setting+"=true")
		}
	}
	out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--set", strings.Join(on, ","))
	if err == nil {
		t.Fatalf("the upgrade with the old settings on succeeded\n%s", out)
	}
	for _, a := range addons {
		if want := "helm install " + a.release() + " oci://"; !strings.Contains(out, want) {
			t.Fatalf("refusal lacks %q:\n%s", want, out)
		}
	}
	for _, setting := range on {
		if !strings.Contains(out, setting) {
			t.Fatalf("refusal lacks %q:\n%s", setting, out)
		}
	}
	if got := p.revision(); got != revision {
		t.Fatalf("release history = %s after the refusal, want %s", got, revision)
	}
	p.requireHandedOver(t, "after a refused upgrade", kept)

	started := time.Now()
	if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("upgrade to the chart after the split: %v\n%s", err, out)
	}
	if !p.handsOver() {
		t.Fatal("the upgrade had no hand-over step")
	}
	p.requireAddons(t, "after the upgrade", nil)
	p.requireHandedOver(t, "after the upgrade", kept)
	for _, a := range addons {
		p.installAddon(t, a)
	}
	t.Logf("moved all seven features in %s", time.Since(started).Round(time.Second))
	p.requireAddons(t, "with every add-on installed", addons)
	p.requireHandedOver(t, "after the add-on installs", kept)
	onReceiverVolume(t, "e2e-addons-data-read", `test "$(cat /data/e2e-marker)" = "$1"; rm /data/e2e-marker`)
	if marker, err := diagnostics.Get(ctx, "e2e-addons-marker", metav1.GetOptions{}); err != nil || marker.Data["marker"] != movedMarker {
		t.Fatalf("data in the diagnostics namespace after the move: %v, %v", marker, err)
	}
	for release, objects := range p.handedOver(t) {
		for name, object := range objects {
			if owner := object.Metadata.Annotations["meta.helm.sh/release-name"]; owner != release {
				t.Fatalf("%s is owned by %q after the add-on installs, want %s", name, owner, release)
			}
		}
	}
	if got := monitoringObjects(t, addonsNamespace); !slices.Equal(got, monitoring) {
		t.Fatalf("monitoring objects = %v after the move, want %v", got, monitoring)
	}

	// An uninstall keeps the data. Services go with their add-on, and so do the
	// certificates between the DNS parts, which a new install issues again, and
	// the captures in the diagnostics namespace, as its chart's notes say.
	for _, objects := range kept {
		maps.DeleteFunc(objects, func(name string, _ keptObject) bool {
			return strings.HasPrefix(name, "service/") || strings.HasPrefix(name, "secret/gameplane-dns-") ||
				name == "namespace/gameplane-diagnostics"
		})
	}
	left := slices.Clone(addons)
	for _, name := range []string{"sftp", "telemetry-receiver", "node-diagnostics", "dns", "monitoring", "mcp-server", "audit-syslog-bridge"} {
		i := slices.IndexFunc(left, func(a addonCase) bool { return a.name == name })
		p.removeAddon(t, left[i])
		left = slices.Delete(left, i, i+1)
		p.requireAddons(t, "without "+name, left)
	}
	p.requireHandedOver(t, "after every uninstall", kept)

	// Each one alone. The receiver and monitoring have their own tests.
	for _, a := range addons {
		if a.name == "telemetry-receiver" || a.name == "monitoring" {
			continue
		}
		p.installAddon(t, a)
		p.requireAddons(t, "with "+a.name+" alone", []addonCase{a})
		p.removeAddon(t, a)
	}
	p.requireHandedOver(t, "after each add-on ran alone", kept)
	p.requireAddons(t, "before the way back", nil)

	giveBack(t)
	if out, err := p.helm("upgrade", p.release, legacy, "--reuse-values", "--wait", "--timeout", "8m"); err != nil {
		t.Fatalf("go back to the chart before the split: %v\n%s", err, out)
	}
	p.requireAddons(t, "back on the chart before the split", inMainChart(addons))
	p.requireHandedOver(t, "back on the chart before the split", kept)
	if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("upgrade across the split again: %v\n%s", err, out)
	}
	p.requireAddons(t, "at the end", nil)
	p.requireHandedOver(t, "after the second move", kept)

	p.installAddon(t, addons[0])
	// The next test reads the panel's view at once, so let the API start with it.
	for _, args := range [][]string{{"restart"}, {"status", "--timeout=5m"}} {
		args = append([]string{"rollout", args[0], "deployment/gameplane-api", "--namespace", addonsNamespace}, args[1:]...)
		if out, err := envInstance.Kubectl(ctx, args...); err != nil {
			t.Fatalf("kubectl %v: %v\n%s", args, err, out)
		}
	}
}

// chartAtVersion copies the working-tree main chart with another chart version.
func chartAtVersion(t *testing.T, p *splitPanel, version string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "gameplane")
	if err := os.CopyFS(dir, os.DirFS(p.chart)); err != nil {
		t.Fatalf("copy the main chart: %v", err)
	}
	file := filepath.Join(dir, "Chart.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read Chart.yaml: %v", err)
	}
	line := regexp.MustCompile(`(?m)^version: .*$`)
	if !line.Match(data) {
		t.Fatal("Chart.yaml has no version line")
	}
	if err := os.WriteFile(file, line.ReplaceAll(data, []byte("version: "+version)), 0o600); err != nil {
		t.Fatalf("write Chart.yaml: %v", err)
	}
	return dir
}

// TestAddon_VersionBehind upgrades the main chart alone (spec 058 quickstart
// 4): the notes name the add-on that stays behind with its upgrade command,
// the add-on keeps running, and across a minor version its chart is refused.
func TestAddon_VersionBehind(t *testing.T) {
	t.Parallel()
	p := newSplitPanel(t, "e2e-addons-version", "e2e-addons-version")
	p.install(p.chart)
	receiver := addonChartDir(receiverRelease)
	if out, err := addonHelm(t.Context(), "dependency", "build", receiver); err != nil {
		t.Fatalf("helm dependency build %s: %v\n%s", receiver, err, out)
	}
	if out, err := p.helm("install", receiverRelease, receiver, "--wait", "--timeout", "5m"); err != nil {
		t.Fatalf("install the telemetry receiver: %v\n%s", err, out)
	}
	record, err := envInstance.K8s.CoreV1().ConfigMaps(p.namespace).Get(t.Context(), "gameplane-addon-telemetry-receiver", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the presence record: %v", err)
	}
	current := record.Data["version"]
	var major, minor, patch int
	if _, err := fmt.Sscanf(current, "%d.%d.%d", &major, &minor, &patch); err != nil {
		t.Fatalf("add-on version %q: %v", current, err)
	}

	newer := fmt.Sprintf("%d.%d.%d", major, minor, patch+1)
	out, err := p.helm("upgrade", p.release, chartAtVersion(t, p, newer), "--reuse-values", "--wait", "--timeout", "6m")
	if err != nil {
		t.Fatalf("upgrade the main chart alone: %v\n%s", err, out)
	}
	want := fmt.Sprintf("helm upgrade %s oci://ghcr.io/gameplanepanel/charts/%s --version %s -n %s --reuse-values   # now at %s",
		receiverRelease, receiverRelease, newer, p.namespace, current)
	if !strings.Contains(out, want) {
		t.Fatalf("notes lack %q:\n%s", want, out)
	}
	if out, err := p.helm("upgrade", receiverRelease, receiver, "--reuse-values", "--wait", "--timeout", "5m"); err != nil {
		t.Fatalf("an add-on one patch version behind must still upgrade: %v\n%s", err, out)
	}

	nextMinor := fmt.Sprintf("%d.%d.0", major, minor+1)
	if out, err := p.helm("upgrade", p.release, chartAtVersion(t, p, nextMinor), "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("upgrade the main chart to the next minor version: %v\n%s", err, out)
	}
	out, err = p.helm("upgrade", receiverRelease, receiver, "--reuse-values")
	if err == nil || !strings.Contains(out, "must have the same minor version as the main chart") || !strings.Contains(out, "--version "+nextMinor) {
		t.Fatalf("add-on upgrade across a minor version: err %v, want the refusal that names version %s\n%s", err, nextMinor, out)
	}
	d, err := envInstance.K8s.AppsV1().Deployments(p.namespace).Get(t.Context(), receiverRelease, metav1.GetOptions{})
	if err != nil || d.Status.AvailableReplicas < 1 {
		t.Fatalf("the receiver must keep running while it is behind: err %v", err)
	}
}

// helmChartCRD stands in for the k3s HelmChart kind, which CI's cluster lacks.
const helmChartCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: helmcharts.helm.cattle.io}
spec:
  group: helm.cattle.io
  names: {kind: HelmChart, listKind: HelmChartList, plural: helmcharts, singular: helmchart}
  scope: Namespaced
  versions:
    - name: v1
      served: true
      storage: true
      schema: {openAPIV3Schema: {type: object, x-kubernetes-preserve-unknown-fields: true}}
`

// TestEmbeddedChart_Applies puts the packaged main chart into an object the
// way k3s users do (spec.chartContent) and applies it client-side (spec 058
// quickstart 5). kubectl copies the whole object into an annotation, which the
// API server limits to 262,144 bytes. Nothing reconciles the object.
//
// On a real k3s cluster the CRD is already there and its controller would
// install the chart, so the test leaves such a cluster alone.
func TestEmbeddedChart_Applies(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	if out, err := addonHelm(ctx, "package", filepath.Join("..", "..", "charts", "gameplane"), "--destination", dir); err != nil {
		t.Fatalf("helm package: %v\n%s", err, out)
	}
	packages, err := filepath.Glob(filepath.Join(dir, "gameplane-*.tgz"))
	if err != nil || len(packages) != 1 {
		t.Fatalf("packaged charts = %v (%v), want one", packages, err)
	}
	chart, err := os.ReadFile(packages[0])
	if err != nil {
		t.Fatalf("read the package: %v", err)
	}
	apply := func(name, content string) {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if out, err := envInstance.Kubectl(ctx, "apply", "--server-side=false", "-f", file); err != nil {
			t.Fatalf("kubectl apply %s (chart of %d bytes): %v\n%s", name, len(chart), err, out)
		}
	}
	const crd = "helmcharts.helm.cattle.io"
	if out, err := envInstance.Kubectl(ctx, "get", "crd/"+crd, "--ignore-not-found", "-o", "name"); err != nil {
		t.Fatalf("look for the HelmChart CRD: %v\n%s", err, out)
	} else if strings.TrimSpace(out) != "" {
		t.Skip("the cluster has its own " + crd + " CRD")
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if out, err := envInstance.Kubectl(cleanup, "delete", "crd/"+crd, "--ignore-not-found"); err != nil {
			t.Logf("delete the HelmChart CRD: %v\n%s", err, out)
		}
	})
	apply("crd.yaml", helmChartCRD)
	if out, err := envInstance.Kubectl(ctx, "wait", "--for=condition=Established", "--timeout=60s", "crd/"+crd); err != nil {
		t.Fatalf("wait for the HelmChart CRD: %v\n%s", err, out)
	}
	apply("chart.yaml", fmt.Sprintf(`apiVersion: helm.cattle.io/v1
kind: HelmChart
metadata: {name: e2e-addons-embedded, namespace: default}
spec: {targetNamespace: gameplane-system, chartContent: %s}
`, base64.StdEncoding.EncodeToString(chart)))
	t.Logf("applied the main chart, %d bytes packaged", len(chart))
}
