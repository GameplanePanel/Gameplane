package handlers

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func registrationSelectionKey(key string) bool { return rbac.RegistrationSelectionKey(key) }

func registrationSelectionCeiling(ctx context.Context, q db.Reader, actorID int64, key string, values []string) (bool, error) {
	p, err := rbac.ReadRegistrationPolicy(ctx, q, actorID)
	if err != nil {
		return false, err
	}
	if key == "cluster:register" {
		return len(values) == 0 && p.Allows(key, rbac.RegistrationCollection), nil
	}
	if !registrationSelectionKey(key) || len(values) == 0 {
		return false, nil
	}
	for _, uid := range values {
		if !p.Allows(key, uid) {
			return false, nil
		}
	}
	return true, nil
}

func registrationTargetOptions(ctx context.Context, q db.Reader, clusters scope.ClusterLister, actor *auth.User, key string) ([]fleetTargetOption, error) {
	out := []fleetTargetOption{}
	if !registrationSelectionKey(key) || actor == nil {
		return out, nil
	}
	p, err := rbac.ReadRegistrationPolicy(ctx, q, actor.ID)
	if err != nil {
		return nil, err
	}
	reg, ok := clusters.(*kube.Registry)
	if !ok || reg == nil {
		return nil, errors.New("registration authority unavailable")
	}
	local := reg.DefaultID()
	if key != "cluster:joinNode" && key != "cluster:issueKubeconfig" && p.Allows(key, rbac.RegistrationCollection) {
		out = append(out, fleetTargetOption{ID: rbac.RegistrationCollection, Name: "All current and future registrations"})
	}
	if key != "cluster:remove" && key != "cluster:configureGateway" && key != "cluster:replaceKubeconfig" {
		target, err := reg.ResolveWorkloadScope(ctx, local, "*")
		if err == nil && p.Allows(key, target.RegistrationUID) {
			out = append(out, fleetTargetOption{ID: target.RegistrationUID, Name: local})
		}
	}
	if key == "cluster:joinNode" || key == "cluster:issueKubeconfig" {
		return out, nil
	}
	registrationsStore := reg.Management().Clusters()
	if registrationsStore == nil {
		return out, nil
	}
	registrations, err := registrationsStore.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	if registrations == nil {
		return nil, errors.New("registration inventory unavailable")
	}
	for _, v := range registrations.Items {
		if v.GetNamespace() != "" || v.GetName() == "" || v.GetName() == local || v.GetName() == "*" {
			continue
		}
		uid := string(v.GetUID())
		if uid != "" && uid != rbac.RegistrationCollection && v.GetDeletionTimestamp() == nil && p.Allows(key, uid) {
			out = append(out, fleetTargetOption{ID: uid, Name: v.GetName()})
		}
	}
	slices.SortFunc(out, func(a, b fleetTargetOption) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
