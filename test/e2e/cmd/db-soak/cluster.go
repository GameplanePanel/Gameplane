package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/GameplanePanel/gameplane/pki"
)

const (
	apiPodSelector = "app.kubernetes.io/name=gameplane-api"
	// apiContainer is the container of an API Pod that runs the panel. A
	// cluster may add others to the Pod, such as the proxy of a service
	// mesh, which are not what the run tests.
	apiContainer = "api"
)

// database reads and disturbs the CloudNativePG cluster of the panel.
type database struct {
	kube      kubernetes.Interface
	namespace string
	cluster   string
}

func (d database) pods(ctx context.Context, role string) ([]corev1.Pod, error) {
	selector := "cnpg.io/cluster=" + d.cluster + ",cnpg.io/podRole=instance"
	if role != "" {
		selector += ",cnpg.io/instanceRole=" + role
	}
	list, err := d.kube.CoreV1().Pods(d.namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, fmt.Errorf("list the database Pods: %w", err)
	}
	return list.Items, nil
}

// settings is what the Cluster object asks for: the run takes the number of
// copies from here, not from the Pods that happen to be ready.
type settings struct {
	copies      int
	image       string
	synchronous string
	// confirming is the number of copies that must confirm a change, 0 with
	// one copy.
	confirming int
	storage    string
	// chart is the version the chart that created the Cluster wrote on it.
	chart string
	major string
}

// following is the number of copies that confirm each change while every
// copy is there: all but the main copy, or 0 where none has to confirm. A
// stopped copy can keep its Pod ready, so the Pods alone do not show it.
func (s settings) following() int {
	if s.confirming < 1 {
		return 0
	}
	return s.copies - 1
}

// changes lists what differs between two readings of the settings.
func (s settings) changes(now settings) []string {
	var out []string
	if s.copies != now.copies {
		out = append(out, fmt.Sprintf("copies %d to %d", s.copies, now.copies))
	}
	if s.image != now.image {
		out = append(out, fmt.Sprintf("image %s to %s", s.image, now.image))
	}
	if s.synchronous != now.synchronous {
		out = append(out, fmt.Sprintf("confirming copies %q to %q", s.synchronous, now.synchronous))
	}
	return out
}

// clusterObject holds the fields of a CloudNativePG Cluster that the run reads.
type clusterObject struct {
	Metadata struct {
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Instances int    `json:"instances"`
		ImageName string `json:"imageName"`
		Storage   struct {
			Size string `json:"size"`
		} `json:"storage"`
		Postgresql struct {
			Synchronous *struct {
				Method         string `json:"method"`
				Number         int    `json:"number"`
				DataDurability string `json:"dataDurability"`
			} `json:"synchronous"`
		} `json:"postgresql"`
	} `json:"spec"`
}

// parseSettings reads the settings from the JSON of a Cluster object.
func parseSettings(raw []byte) (settings, error) {
	var object clusterObject
	if err := json.Unmarshal(raw, &object); err != nil {
		return settings{}, fmt.Errorf("decode the Cluster: %w", err)
	}
	out := settings{
		copies:      object.Spec.Instances,
		image:       object.Spec.ImageName,
		storage:     object.Spec.Storage.Size,
		synchronous: "none",
		chart:       object.Metadata.Labels["app.kubernetes.io/version"],
		major:       object.Metadata.Annotations["gameplane.local/postgres-major"],
	}
	if sync := object.Spec.Postgresql.Synchronous; sync != nil {
		out.confirming = sync.Number
		out.synchronous = fmt.Sprintf("%s %d %s", sync.Method, sync.Number, sync.DataDurability)
	}
	switch {
	case out.copies < 1:
		return out, fmt.Errorf("the Cluster asks for %d copies", out.copies)
	case out.copies > 1 && out.confirming < 1:
		return out, fmt.Errorf("the Cluster has %d copies and none that must confirm a change: this run would prove nothing about lost writes", out.copies)
	case out.image == "" || out.chart == "" || out.major == "":
		return out, fmt.Errorf("the Cluster does not name its image (%q), the version of its chart (%q) or its PostgreSQL major version (%q): was it created by the Gameplane chart?", out.image, out.chart, out.major)
	}
	return out, nil
}

// settings reads the Cluster object. The service account may read this one
// object and no other.
func (d database) settings(ctx context.Context) (settings, error) {
	raw, err := d.kube.CoreV1().RESTClient().Get().
		AbsPath("/apis/postgresql.cnpg.io/v1/namespaces", d.namespace, "clusters", d.cluster).DoRaw(ctx)
	if err != nil {
		return settings{}, fmt.Errorf("read the Cluster %s: %w", d.cluster, err)
	}
	return parseSettings(raw)
}

// versions returns the CloudNativePG version that manages the copies and
// what the nodes resolved the database image to. Copies managed by two
// versions, or one without a version, are an error.
func (d database) versions(ctx context.Context) (operator string, images []string, err error) {
	pods, err := d.pods(ctx, "")
	if err != nil {
		return "", nil, err
	}
	seen := map[string]bool{}
	for i := range pods {
		version := pods[i].Annotations["cnpg.io/operatorVersion"]
		if version == "" || (operator != "" && version != operator) {
			return "", nil, fmt.Errorf("the copy %s is managed by CloudNativePG %q, another by %q", pods[i].Name, version, operator)
		}
		operator = version
		for _, c := range pods[i].Status.ContainerStatuses {
			if c.ImageID != "" && !seen[c.ImageID] {
				seen[c.ImageID] = true
				images = append(images, c.ImageID)
			}
		}
	}
	if operator == "" || len(images) == 0 {
		return "", nil, fmt.Errorf("the database Pods name no CloudNativePG version or no image")
	}
	return operator, images, nil
}

// confirmingMetric is the main copy's own count of the copies that confirm
// each change (ConfigMap gameplane-db-monitoring of the chart).
const confirmingMetric = "cnpg_gameplane_replication_confirming"

// confirming reads that count from the metrics port of the main copy, which
// the NetworkPolicy of job.yaml opens to this tool.
func (d database) confirming(ctx context.Context, client *http.Client) (int, error) {
	pods, err := d.pods(ctx, "primary")
	if err != nil {
		return 0, err
	}
	if len(pods) != 1 || pods[0].Status.PodIP == "" {
		return 0, fmt.Errorf("%d main copies with an address, want 1", len(pods))
	}
	page, err := metricsPage(ctx, client, "http", pods[0].Status.PodIP, 9187)
	if err != nil {
		return 0, err
	}
	defer func() { _ = page.Close() }()
	return metricValue(page, confirmingMetric)
}

// ready counts the copies that answer, and reports whether one of them is the
// main copy.
func (d database) ready(ctx context.Context) (copies int, hasMain bool, err error) {
	pods, err := d.pods(ctx, "")
	if err != nil {
		return 0, false, err
	}
	for i := range pods {
		if !podReady(&pods[i]) {
			continue
		}
		copies++
		if pods[i].Labels["cnpg.io/instanceRole"] == "primary" {
			hasMain = true
		}
	}
	return copies, hasMain, nil
}

func podReady(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// killMain deletes the Pod of the main copy without a grace period and
// returns its name.
func (d database) killMain(ctx context.Context) (string, error) {
	pods, err := d.pods(ctx, "primary")
	if err != nil {
		return "", err
	}
	if len(pods) != 1 {
		return "", fmt.Errorf("%d main copies, want 1", len(pods))
	}
	now := int64(0)
	err = d.kube.CoreV1().Pods(d.namespace).Delete(ctx, pods[0].Name, metav1.DeleteOptions{GracePeriodSeconds: &now})
	if err != nil {
		return "", fmt.Errorf("delete the main copy %s: %w", pods[0].Name, err)
	}
	return pods[0].Name, nil
}

// apiState is what one look at the API Pods shows.
type apiState struct {
	// addresses holds the address of every ready Pod.
	addresses []string
	// restarts holds the restarts of the api container of each Pod, by the
	// Pod's UID.
	restarts map[string]int
	// images holds the image of every container, as the node resolved it,
	// and asked the image each Pod was told to run.
	images []string
	asked  []string
	// unresolved counts the api containers whose image no node has resolved
	// yet, and missing the Pods without a container of that name.
	unresolved int
	missing    int
}

// checkImage reports why the API Pods do not provably run the image want: a
// reference with a digest must be what the nodes resolved, and a reference
// with a tag what every Pod was told to run, with a digest resolved for it.
func (a apiState) checkImage(want string) error {
	switch {
	case len(a.restarts) == 0:
		return fmt.Errorf("no API Pod")
	case a.missing > 0:
		return fmt.Errorf("%d API Pod(s) have no container named %s", a.missing, apiContainer)
	case a.unresolved > 0 || len(a.images) == 0:
		return fmt.Errorf("%d API container(s) have no resolved image yet", a.unresolved)
	}
	if _, digest, pinned := strings.Cut(want, "@"); pinned {
		for _, id := range a.images {
			if !strings.HasSuffix(id, "@"+digest) {
				return fmt.Errorf("an API Pod runs %s, not %s", id, want)
			}
		}
		return nil
	}
	for _, image := range a.asked {
		if image != want {
			return fmt.Errorf("an API Pod was told to run %s, not %s", image, want)
		}
	}
	if len(a.images) != 1 {
		return fmt.Errorf("the API Pods run %d different images of %s: %s", len(a.images), want, strings.Join(a.images, ", "))
	}
	return nil
}

func apiPods(ctx context.Context, kube kubernetes.Interface, namespace string) (apiState, error) {
	list, err := kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: apiPodSelector})
	if err != nil {
		return apiState{}, fmt.Errorf("list the API Pods: %w", err)
	}
	return podsState(list.Items), nil
}

// podsState reads the api container of each Pod and no other: its image as
// asked and as resolved, and its restarts.
func podsState(pods []corev1.Pod) apiState {
	state := apiState{restarts: map[string]int{}}
	seen := map[string]bool{}
	for i := range pods {
		pod := &pods[i]
		asked := false
		for _, c := range pod.Spec.Containers {
			if c.Name == apiContainer {
				asked = true
				state.asked = append(state.asked, c.Image)
			}
		}
		count, resolved := 0, false
		for _, c := range pod.Status.ContainerStatuses {
			if c.Name != apiContainer {
				continue
			}
			count = int(c.RestartCount)
			if c.ImageID != "" {
				resolved = true
				if !seen[c.ImageID] {
					seen[c.ImageID] = true
					state.images = append(state.images, c.ImageID)
				}
			}
		}
		switch {
		case !asked:
			state.missing++
		case !resolved:
			state.unresolved++
		}
		state.restarts[string(pod.UID)] = count
		if podReady(pod) && pod.Status.PodIP != "" {
			state.addresses = append(state.addresses, pod.Status.PodIP)
		}
	}
	return state
}

// restartCounter counts the container restarts of the API during the run. A
// sum over the Pods of the moment would lose the restarts of a Pod that was
// replaced, and with them hide those of the Pod that replaced it.
type restartCounter struct {
	// base holds what each Pod of the start had already counted.
	base map[string]int
	// highest holds the most restarts seen for each Pod.
	highest map[string]int
	// gone and added hold the Pods of the start that went missing and the
	// Pods that came since.
	gone, added map[string]bool
}

func newRestartCounter(start map[string]int) *restartCounter {
	return &restartCounter{base: start, highest: map[string]int{}, gone: map[string]bool{}, added: map[string]bool{}}
}

// add takes one look at the Pods and returns the restarts since the start. A
// Pod that was not there at the start counts from zero.
func (c *restartCounter) add(now map[string]int) int {
	total := 0
	for uid, count := range now {
		c.highest[uid] = max(c.highest[uid], count)
		if _, old := c.base[uid]; old {
			continue
		}
		c.added[uid] = true
	}
	for uid := range c.base {
		if _, there := now[uid]; !there {
			c.gone[uid] = true
		}
	}
	for uid, count := range c.highest {
		total += max(0, count-c.base[uid])
	}
	return total
}

// replaced returns how many Pods of the start were missing at some look, and
// how many Pods were seen that the start did not have. Both stay counted
// when the Pod set looks the same again later.
func (c *restartCounter) replaced() (gone, added int) {
	return len(c.gone), len(c.added)
}

// apiMetrics returns a client for the metrics port of the API, which lets in
// only the monitoring certificate. Each Pod is dialed by its own address, and
// its certificate is checked by the name of the Service.
func apiMetrics(pkiDir, namespace string) *http.Client {
	caller := pki.Client{Source: pki.DirSource(pkiDir), Expect: pki.Expect{Role: pki.RoleAPI}}
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialTLSContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			// Built again for every connection: the certificate is renewed
			// during a long run.
			config, err := caller.TLSConfig("gameplane-api." + namespace + ".svc")
			if err != nil {
				return nil, fmt.Errorf("use the monitoring certificate: %w", err)
			}
			dialer := tls.Dialer{Config: config}
			return dialer.DialContext(ctx, network, address)
		},
	}}
}

// metricsPage opens the metrics page of one Pod. The database, which is not a
// part of Gameplane, serves its own over plain HTTP.
func metricsPage(ctx context.Context, client *http.Client, scheme, address string, port int) (io.ReadCloser, error) {
	target := scheme + "://" + net.JoinHostPort(address, strconv.Itoa(port)) + "/metrics"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build the metrics request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read the metrics of %s: %w", address, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("metrics of %s: status %d", address, resp.StatusCode)
	}
	return resp.Body, nil
}

// poolConnections reads how many database connections one API Pod holds open,
// from the connection pool numbers on its metrics port.
func poolConnections(ctx context.Context, client *http.Client, address string, port int) (int, error) {
	page, err := metricsPage(ctx, client, "https", address, port)
	if err != nil {
		return 0, err
	}
	defer func() { _ = page.Close() }()
	return openConnections(page)
}

// openConnections finds go_sql_open_connections in a metrics page.
func openConnections(page io.Reader) (int, error) {
	return metricValue(page, "go_sql_open_connections")
}

// metricValue finds the first series of the metric name in a metrics page.
func metricValue(page io.Reader, name string) (int, error) {
	scanner := bufio.NewScanner(page)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		rest, found := strings.CutPrefix(line, name)
		if !found || (!strings.HasPrefix(rest, " ") && !strings.HasPrefix(rest, "{")) {
			continue
		}
		fields := strings.Fields(line)
		value, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if err != nil {
			return 0, fmt.Errorf("parse %q: %w", line, err)
		}
		return int(value), nil
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("read the metrics page: %w", err)
	}
	return 0, fmt.Errorf("the metrics page has no %s", name)
}

// saveResult writes the result so far into a ConfigMap, which outlives the Pod.
func saveResult(ctx context.Context, kube kubernetes.Interface, namespace, name string, res *result) error {
	raw, err := res.json()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	want := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Data:       map[string]string{"summary.txt": res.summary(), "result.json": raw},
	}
	maps := kube.CoreV1().ConfigMaps(namespace)
	if _, err := maps.Update(ctx, want, metav1.UpdateOptions{}); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("update ConfigMap %s: %w", name, err)
	}
	if _, err := maps.Create(ctx, want, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("create ConfigMap %s: %w", name, err)
	}
	return nil
}
