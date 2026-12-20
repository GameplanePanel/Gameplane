package reset

import (
	"context"
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type registrationPages struct {
	kube.ClusterStore
	pages map[string]*unstructured.UnstructuredList
}

func (s registrationPages) List(_ context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	p, ok := s.pages[opts.Continue]
	if !ok {
		return nil, errors.New("unavailable registration page")
	}
	return p, nil
}

func (registrationPages) Get(context.Context, string, metav1.GetOptions, ...string) (*unstructured.Unstructured, error) {
	return nil, errors.New("registration offline")
}

func TestResetRequiresCompleteRegistrationInventory(t *testing.T) {
	reg := kube.NewRegistry(scope.DefaultCluster)
	page := func(name string, uid types.UID, revision, next string) *unstructured.UnstructuredList {
		r := unstructured.Unstructured{}
		r.SetName(name)
		r.SetUID(uid)
		p := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{r}}
		p.SetResourceVersion(revision)
		p.SetContinue(next)
		return p
	}
	pages := registrationPages{pages: map[string]*unstructured.UnstructuredList{
		"":       page("east", "uid-a", "1", "second"),
		"second": page("west", "uid-b", "1", ""),
	}}
	reg.SetManagement(&kube.Client{ClusterStore: pages})
	got, err := Observe(t.Context(), reg, "credentials", true)
	if err != nil || len(got) != 2 || got[0].Cluster != "east" || got[0].Registration != "uid-a" ||
		got[1].Cluster != "west" || got[1].Registration != "uid-b" || !got[0].Unknown || !got[1].Unknown || got[1].Namespace != "*" {
		t.Fatalf("offline registrations must survive pagination: %+v, %v", got, err)
	}
	returning, err := ObserveCluster(t.Context(), reg, "credentials", "west")
	if err != nil || len(returning) != 1 || returning[0].Registration != "uid-b" || !returning[0].Unknown {
		t.Fatalf("later-page returning registration lost: %+v, %v", returning, err)
	}
	incomplete := page("west", "uid-b", "1", "")
	n := int64(1)
	incomplete.SetRemainingItemCount(&n)
	for name, second := range map[string]*unstructured.UnstructuredList{
		"unavailable":          nil,
		"missing UID":          page("west", "", "1", ""),
		"reserved local name":  page(scope.DefaultCluster, "uid-b", "1", ""),
		"repeated name":        page("east", "uid-b", "1", ""),
		"repeated UID":         page("west", "uid-a", "1", ""),
		"new revision":         page("west", "uid-b", "2", ""),
		"looping continuation": page("west", "uid-b", "1", "second"),
		"unreturned rows":      incomplete,
	} {
		t.Run(name, func(t *testing.T) {
			pages.pages["second"] = second
			if got, err := Observe(t.Context(), reg, "credentials", true); err == nil || len(got) != 0 {
				t.Fatalf("accepted partial inventory: %+v, %v", got, err)
			}
		})
	}
}
