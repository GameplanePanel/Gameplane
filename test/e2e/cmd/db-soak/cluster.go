package main

import (
	"bufio"
	"context"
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
)

const apiPodSelector = "app.kubernetes.io/name=gameplane-api"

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

// apiPods returns the address of every ready API Pod and the number of
// container restarts of all API Pods.
func apiPods(ctx context.Context, kube kubernetes.Interface, namespace string) (addresses []string, restarts int, err error) {
	list, err := kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: apiPodSelector})
	if err != nil {
		return nil, 0, fmt.Errorf("list the API Pods: %w", err)
	}
	for i := range list.Items {
		pod := &list.Items[i]
		for _, c := range pod.Status.ContainerStatuses {
			restarts += int(c.RestartCount)
		}
		if podReady(pod) && pod.Status.PodIP != "" {
			addresses = append(addresses, pod.Status.PodIP)
		}
	}
	return addresses, restarts, nil
}

// poolConnections reads how many database connections one API Pod holds open,
// from the connection pool numbers on its metrics port.
func poolConnections(ctx context.Context, client *http.Client, address string, port int) (int, error) {
	target := "http://" + net.JoinHostPort(address, strconv.Itoa(port)) + "/metrics"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, fmt.Errorf("build the metrics request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("read the metrics of %s: %w", address, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("metrics of %s: status %d", address, resp.StatusCode)
	}
	return openConnections(resp.Body)
}

// openConnections finds go_sql_open_connections in a metrics page.
func openConnections(page io.Reader) (int, error) {
	scanner := bufio.NewScanner(page)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "go_sql_open_connections") {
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
	return 0, fmt.Errorf("the metrics page has no go_sql_open_connections")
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
