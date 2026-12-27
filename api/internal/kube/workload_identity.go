package kube

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// ErrWorkloadNamespaceAbsent identifies a confirmed missing workload
// namespace after a successful registration check. A missing registration
// or an unqualified gateway 404 cannot establish empty coverage.
var ErrWorkloadNamespaceAbsent = errors.New("workload namespace absent")

// ResolveWorkloadScope checks both the credential-bound registration and the
// live namespace. The registration backend is authoritative even when a
// replica's watch still has the previous client under a reused cluster name.
// A local cluster has no registration CR: kube-system's UID identifies it.
func (r *Registry) ResolveWorkloadScope(ctx context.Context, cluster, namespace string) (scope.WorkloadIdentity, error) {
	return r.ResolveWorkloadScopeIn(ctx, nil, cluster, namespace)
}

// ResolveWorkloadScopeIn performs the same live checks while a panel
// transaction is open. Standalone registrations share that transaction.
func (r *Registry) ResolveWorkloadScopeIn(ctx context.Context, tx *sql.Tx, cluster, namespace string) (scope.WorkloadIdentity, error) {
	var target scope.WorkloadIdentity
	if cluster == "" || cluster == "*" {
		return target, scope.ErrForbiddenCluster
	}
	if namespace != "*" && !scope.Allowed(namespace) {
		return target, scope.ErrForbiddenNamespace
	}
	start := r.workloadClient(cluster)
	client, uid := start.client, start.uid
	if client == nil || client.Typed == nil {
		return target, scope.ErrForbiddenCluster
	}
	target = scope.WorkloadIdentity{Cluster: cluster, Namespace: namespace}
	if cluster == r.DefaultID() {
		if start.management.IsStandalone() {
			return scope.WorkloadIdentity{}, scope.ErrForbiddenCluster
		}
		localUID, err := workloadNamespaceUID(ctx, client, metav1.NamespaceSystem)
		if err != nil {
			return scope.WorkloadIdentity{}, err
		}
		target.RegistrationUID = localUID
	} else {
		if uid == "" {
			return scope.WorkloadIdentity{}, scope.ErrForbiddenCluster
		}
		registration, err := readWorkloadRegistration(ctx, tx, start.management, cluster)
		if err != nil {
			return scope.WorkloadIdentity{}, fmt.Errorf("verify cluster registration: %w", err)
		}
		if registration == nil || registration.GetName() != cluster || registration.GetNamespace() != "" || registration.GetDeletionTimestamp() != nil || registration.GetUID() != uid ||
			start.tracked && registrationCredentials(registration) != start.credentials {
			return scope.WorkloadIdentity{}, scope.ErrForbiddenCluster
		}
		target.RegistrationUID = string(uid)
	}
	if namespace != "*" {
		namespaceUID, err := workloadNamespaceUID(ctx, client, namespace)
		if err != nil {
			var status apierrors.APIStatus
			if apierrors.IsNotFound(err) && errors.As(err, &status) && ctx.Err() == nil && r.workloadClient(cluster) == start {
				details := status.Status().Details
				if details != nil && details.Group == "" && details.Kind == "namespaces" && details.Name == namespace {
					return scope.WorkloadIdentity{}, fmt.Errorf("%w: %w", ErrWorkloadNamespaceAbsent, err)
				}
			}
			return scope.WorkloadIdentity{}, err
		}
		target.NamespaceUID = namespaceUID
	}
	// A concurrent removal or replacement invalidates what we just read.
	if err := ctx.Err(); err != nil {
		return scope.WorkloadIdentity{}, err
	}
	if r.workloadClient(cluster) != start {
		return scope.WorkloadIdentity{}, scope.ErrForbiddenCluster
	}
	return target, nil
}

func readWorkloadRegistration(ctx context.Context, tx *sql.Tx, management *Client, cluster string) (*unstructured.Unstructured, error) {
	registrations := management.Clusters()
	if registrations == nil {
		return nil, scope.ErrForbiddenCluster
	}
	if tx == nil || !management.IsStandalone() {
		return registrations.Get(ctx, cluster, metav1.GetOptions{})
	}
	reader, ok := registrations.(interface {
		GetRegistrationIn(context.Context, *sql.Tx, string) (*unstructured.Unstructured, error)
	})
	if !ok {
		return nil, scope.ErrForbiddenCluster
	}
	return reader.GetRegistrationIn(ctx, tx, cluster)
}

func workloadNamespaceUID(ctx context.Context, client *Client, namespace string) (string, error) {
	ns, err := client.Typed.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("verify namespace identity: %w", err)
	}
	if ns == nil || ns.Name != namespace || ns.UID == "" || ns.DeletionTimestamp != nil {
		return "", errors.New("namespace has no active identity")
	}
	return string(ns.UID), nil
}
