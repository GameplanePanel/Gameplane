package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/retry"
)

const (
	benchLabel     = "gameplane.local/scale-bench"
	benchSelector  = benchLabel + "=true"
	fixtureName    = "scale-bench"
	realTemplate   = "scale-bench-real"
	realPrefix     = "sb-real-"
	serversPerNode = 50
	parallelism    = 32
)

var (
	serverGVR   = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "gameservers"}
	templateGVR = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "gametemplates"}
)

type cluster struct {
	kube      kubernetes.Interface
	dyn       dynamic.Interface
	rest      *rest.Config
	namespace string

	monitoring monitoringClient
}

func benchMeta(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Labels: map[string]string{benchLabel: "true"}}
}

func ignoreExists(err error) error {
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

func ignoreNotFound(err error) error {
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// forEach runs fn for every item with bounded parallelism and joins errors.
func forEach[T any](items []T, fn func(T) error) error {
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	slots := make(chan struct{}, parallelism)
	for _, item := range items {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if err := fn(item); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// ensureBase creates the GameTemplate and StorageClass.
func (c *cluster) ensureBase(ctx context.Context) error {
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": fixtureName, "labels": map[string]any{benchLabel: "true"}},
		"spec": map[string]any{
			"displayName": "Scale benchmark",
			"game":        fixtureName,
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "sleep 100000"},
			// Required by the operator's default restricted workload profile.
			"security": map[string]any{
				"runAsUser": int64(1000), "runAsGroup": int64(1000), "fsGroup": int64(1000),
			},
			"ports": []any{map[string]any{
				"name": "game", "containerPort": int64(25565), "advertise": true, "protocol": "TCP",
			}},
		},
	}}
	if err := c.createTemplate(ctx, tmpl); err != nil {
		return err
	}
	mode := storagev1.VolumeBindingImmediate
	_, err := c.kube.StorageV1().StorageClasses().Create(ctx, &storagev1.StorageClass{
		ObjectMeta:        benchMeta(fixtureName),
		Provisioner:       "kubernetes.io/no-provisioner",
		VolumeBindingMode: &mode,
	}, metav1.CreateOptions{})
	if err = ignoreExists(err); err != nil {
		return fmt.Errorf("create StorageClass: %w", err)
	}
	return nil
}

func (c *cluster) createTemplate(ctx context.Context, tmpl *unstructured.Unstructured) error {
	_, err := c.dyn.Resource(templateGVR).Create(ctx, tmpl, metav1.CreateOptions{})
	if err = ignoreExists(err); err != nil {
		return fmt.Errorf("create GameTemplate %s: %w", tmpl.GetName(), err)
	}
	return nil
}

func realServerName(i int) string { return fmt.Sprintf("%s%d", realPrefix, i) }

// createRealServers makes count servers that run on the cluster's own nodes with
// the real agent. Their "game" is a shell that writes one log line per second.
func (c *cluster) createRealServers(ctx context.Context, count int) error {
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": realTemplate, "labels": map[string]any{benchLabel: "true"}},
		"spec": map[string]any{
			"displayName": "Stability run",
			"game":        realTemplate,
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "(while true; do date >> /data/game.log; sleep 1; done) & exec sh"},
			"consoleMode": "pty",
			"logPath":     "/data/game.log",
			"security": map[string]any{
				"runAsUser": int64(1000), "runAsGroup": int64(1000), "fsGroup": int64(1000),
			},
			"ports": []any{map[string]any{
				"name": "game", "containerPort": int64(25565), "advertise": true, "protocol": "TCP",
			}},
		},
	}}
	if err := c.createTemplate(ctx, tmpl); err != nil {
		return err
	}
	for i := range count {
		name := realServerName(i)
		gs := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1",
			"kind":       "GameServer",
			"metadata": map[string]any{
				"name": name, "namespace": c.namespace, "labels": map[string]any{benchLabel: "true"},
			},
			"spec": map[string]any{
				"templateRef": map[string]any{"name": realTemplate},
				"storage":     map[string]any{"size": "1Gi"},
			},
		}}
		if _, err := c.dyn.Resource(serverGVR).Namespace(c.namespace).Create(ctx, gs, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("create GameServer %s: %w", name, err)
		}
	}
	return nil
}

// createPV makes a pre-bound volume for the server's data claim.
func (c *cluster) createPV(ctx context.Context, id, server string) error {
	pv := &corev1.PersistentVolume{
		ObjectMeta: benchMeta(fixtureName + "-" + id),
		Spec: corev1.PersistentVolumeSpec{
			Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
			AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
			StorageClassName:              fixtureName,
			ClaimRef:                      &corev1.ObjectReference{Namespace: c.namespace, Name: server + "-data"},
			PersistentVolumeSource: corev1.PersistentVolumeSource{
				HostPath: &corev1.HostPathVolumeSource{Path: "/tmp/" + fixtureName + "/" + id},
			},
		},
	}
	_, err := c.kube.CoreV1().PersistentVolumes().Create(ctx, pv, metav1.CreateOptions{})
	if err = ignoreExists(err); err != nil {
		return fmt.Errorf("create PV %s: %w", pv.Name, err)
	}
	return nil
}

// ensureNodes creates fake KWOK nodes 0..count-1.
func (c *cluster) ensureNodes(ctx context.Context, count int) error {
	nodes := c.kube.CoreV1().Nodes()
	for i := range count {
		name := fmt.Sprintf("%s-node-%d", fixtureName, i)
		node := &corev1.Node{ObjectMeta: benchMeta(name)}
		node.Labels["type"] = "kwok"
		node.Labels["kubernetes.io/hostname"] = name
		node.Annotations = map[string]string{"kwok.x-k8s.io/node": "fake"}
		node.Spec.Taints = []corev1.Taint{{Key: "kwok.x-k8s.io/node", Value: "fake", Effect: corev1.TaintEffectNoSchedule}}
		_, err := nodes.Create(ctx, node, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("create node %s: %w", name, err)
		}
		capacity := corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("1000"),
			corev1.ResourceMemory: resource.MustParse("4Ti"),
			corev1.ResourcePods:   resource.MustParse("1000"),
		}
		err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
			cur, err := nodes.Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return fmt.Errorf("get node: %w", err)
			}
			cur.Status.Capacity, cur.Status.Allocatable = capacity, capacity
			_, err = nodes.UpdateStatus(ctx, cur, metav1.UpdateOptions{})
			return err
		})
		if err != nil {
			return fmt.Errorf("set node %s status: %w", name, err)
		}
	}
	return nil
}

func (c *cluster) createServer(ctx context.Context, name string) error {
	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata": map[string]any{
			"name": name, "namespace": c.namespace, "labels": map[string]any{benchLabel: "true"},
		},
		"spec": map[string]any{
			"templateRef":  map[string]any{"name": fixtureName},
			"storage":      map[string]any{"size": "1Gi", "storageClassName": fixtureName},
			"nodeSelector": map[string]any{"type": "kwok"},
			"tolerations": []any{map[string]any{
				"key": "kwok.x-k8s.io/node", "operator": "Equal", "value": "fake", "effect": "NoSchedule",
			}},
		},
	}}
	if _, err := c.dyn.Resource(serverGVR).Namespace(c.namespace).Create(ctx, gs, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("create GameServer %s: %w", name, err)
	}
	return nil
}

func (c *cluster) deleteServer(ctx context.Context, name string) error {
	err := c.dyn.Resource(serverGVR).Namespace(c.namespace).Delete(ctx, name, metav1.DeleteOptions{})
	if err = ignoreNotFound(err); err != nil {
		return fmt.Errorf("delete GameServer %s: %w", name, err)
	}
	return nil
}

func (c *cluster) listServers(ctx context.Context) ([]string, error) {
	list, err := c.dyn.Resource(serverGVR).Namespace(c.namespace).List(ctx, metav1.ListOptions{LabelSelector: benchSelector})
	if err != nil {
		return nil, fmt.Errorf("list GameServers: %w", err)
	}
	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.GetName())
	}
	return names, nil
}

// deleteVolumes removes the fixture claims (the operator keeps them) and
// volumes. An empty id removes all of them.
func (c *cluster) deleteVolumes(ctx context.Context, server, id string) error {
	claims := c.kube.CoreV1().PersistentVolumeClaims(c.namespace)
	volumes := c.kube.CoreV1().PersistentVolumes()
	if id != "" {
		claimErr := ignoreNotFound(claims.Delete(ctx, server+"-data", metav1.DeleteOptions{}))
		pvErr := ignoreNotFound(volumes.Delete(ctx, fixtureName+"-"+id, metav1.DeleteOptions{}))
		if err := errors.Join(claimErr, pvErr); err != nil {
			return fmt.Errorf("delete volumes of %s: %w", server, err)
		}
		return nil
	}
	list, err := claims.List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list PVCs: %w", err)
	}
	var names []string
	for _, p := range list.Items {
		fake := p.Spec.StorageClassName != nil && *p.Spec.StorageClassName == fixtureName && strings.HasPrefix(p.Name, "sb-")
		if fake || strings.HasPrefix(p.Name, realPrefix) {
			names = append(names, p.Name)
		}
	}
	claimErr := forEach(names, func(n string) error {
		return ignoreNotFound(claims.Delete(ctx, n, metav1.DeleteOptions{}))
	})
	pvs, err := volumes.List(ctx, metav1.ListOptions{LabelSelector: benchSelector})
	if err != nil {
		return fmt.Errorf("list PVs: %w", err)
	}
	pvErr := forEach(pvs.Items, func(p corev1.PersistentVolume) error {
		return ignoreNotFound(volumes.Delete(ctx, p.Name, metav1.DeleteOptions{}))
	})
	if err := errors.Join(claimErr, pvErr); err != nil {
		return fmt.Errorf("delete volumes: %w", err)
	}
	// Claims and volumes stay until their pods are gone; the next run reuses the names.
	var listErr error
	if err := waitFor(ctx, time.Second, func() bool {
		left, err := claims.List(ctx, metav1.ListOptions{})
		if listErr = err; err != nil {
			return false
		}
		leftPVs, err := volumes.List(ctx, metav1.ListOptions{LabelSelector: benchSelector, Limit: 1})
		if listErr = err; err != nil || len(leftPVs.Items) > 0 {
			return false
		}
		return !slices.ContainsFunc(left.Items, func(p corev1.PersistentVolumeClaim) bool {
			return slices.Contains(names, p.Name)
		})
	}); err != nil {
		return fmt.Errorf("wait for volume deletion: %w", errors.Join(err, listErr))
	}
	return nil
}

// deleteBase removes nodes, template and StorageClass.
func (c *cluster) deleteBase(ctx context.Context) error {
	var errs []error
	nodes, err := c.kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: benchSelector})
	if err != nil {
		errs = append(errs, fmt.Errorf("list nodes: %w", err))
	} else {
		for _, n := range nodes.Items {
			errs = append(errs, ignoreNotFound(c.kube.CoreV1().Nodes().Delete(ctx, n.Name, metav1.DeleteOptions{})))
		}
	}
	errs = append(errs,
		ignoreNotFound(c.dyn.Resource(templateGVR).Delete(ctx, fixtureName, metav1.DeleteOptions{})),
		ignoreNotFound(c.dyn.Resource(templateGVR).Delete(ctx, realTemplate, metav1.DeleteOptions{})),
		ignoreNotFound(c.kube.StorageV1().StorageClasses().Delete(ctx, fixtureName, metav1.DeleteOptions{})))
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("delete base fixtures: %w", err)
	}
	return nil
}
