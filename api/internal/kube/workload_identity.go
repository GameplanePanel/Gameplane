package kube

import (
	"context"
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// ResolveWorkloadScope checks both the credential-bound registration and the
// live namespace. The registration backend is authoritative even when a
// replica's watch still has the previous client under a reused cluster name.
// A local cluster has no registration CR: kube-system's UID identifies it.
func (r *Registry) ResolveWorkloadScope(ctx context.Context, cluster, namespace string) (scope.WorkloadIdentity, error) {
	var target scope.WorkloadIdentity
	if cluster == "" || cluster == "*" {
		return target, scope.ErrForbiddenCluster
	}
	if namespace != "*" && !scope.Allowed(namespace) {
		return target, scope.ErrForbiddenNamespace
	}
	r.mu.RLock()
	client, uid := r.clients[cluster], r.uids[cluster]
	credentials, tracked := r.identities[cluster]
	r.mu.RUnlock()
	if client == nil || client.Typed == nil {
		return target, scope.ErrForbiddenCluster
	}
	target = scope.WorkloadIdentity{Cluster: cluster, Namespace: namespace}
	if cluster == r.DefaultID() {
		if r.Management().IsStandalone() {
			return scope.WorkloadIdentity{}, scope.ErrForbiddenCluster
		}
		localUID, err := workloadNamespaceUID(ctx, client, metav1.NamespaceSystem)
		if err != nil {
			return scope.WorkloadIdentity{}, err
		}
		target.RegistrationUID = localUID
	} else {
		registrations := r.Management().Clusters()
		if registrations == nil || uid == "" {
			return scope.WorkloadIdentity{}, scope.ErrForbiddenCluster
		}
		registration, err := registrations.Get(ctx, cluster, metav1.GetOptions{})
		if err != nil {
			return scope.WorkloadIdentity{}, fmt.Errorf("verify cluster registration: %w", err)
		}
		if registration == nil || registration.GetName() != cluster || registration.GetNamespace() != "" || registration.GetDeletionTimestamp() != nil || registration.GetUID() != uid ||
			tracked && registrationCredentials(registration) != credentials {
			return scope.WorkloadIdentity{}, scope.ErrForbiddenCluster
		}
		target.RegistrationUID = string(uid)
	}
	if namespace != "*" {
		namespaceUID, err := workloadNamespaceUID(ctx, client, namespace)
		if err != nil {
			return scope.WorkloadIdentity{}, err
		}
		target.NamespaceUID = namespaceUID
	}
	// A concurrent removal or replacement invalidates what we just read.
	r.mu.RLock()
	latest, stillTracked := r.identities[cluster]
	current := r.clients[cluster] == client && r.uids[cluster] == uid && tracked == stillTracked && latest == credentials
	r.mu.RUnlock()
	if !current {
		return scope.WorkloadIdentity{}, scope.ErrForbiddenCluster
	}
	return target, nil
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
