package kube

import (
	"context"
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

func listServersFake(objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		GVRs["servers"]: "GameServerList",
	}, objs...)
}

func listServersObj(ns, name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": ns},
	}}
}

func TestRegistryListServers_UnregisteredCluster(t *testing.T) {
	r := NewRegistry("local")
	if _, err := r.ListServers(t.Context(), "ghost", "gameplane-games"); err == nil {
		t.Fatal("ListServers on an unregistered cluster returned nil error")
	}
}

func TestRegistryRefusesIncompleteInventoryClients(t *testing.T) {
	r := NewRegistry("local")
	for _, client := range []*Client{nil, {}} {
		r.Set("remote", client)
		if _, err := r.GetServer(t.Context(), "remote", "games", "arena"); err == nil {
			t.Fatal("read from incomplete inventory")
		}
		if _, err := r.ListServers(t.Context(), "remote", "games"); err == nil {
			t.Fatal("listed incomplete inventory")
		}
	}
}

func TestRegistryListServers_ListsOnlyTheNamespace(t *testing.T) {
	dyn := listServersFake(
		listServersObj("gameplane-games", "alpha"),
		listServersObj("gameplane-games", "beta"),
		listServersObj("other", "gamma"),
	)
	r := NewRegistry("local")
	r.Set("local", &Client{Dynamic: dyn})

	items, err := r.ListServers(t.Context(), "local", "gameplane-games")
	if err != nil {
		t.Fatalf("ListServers: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("ListServers returned %d items, want 2", len(items))
	}
	got := map[string]bool{}
	for i := range items {
		got[items[i].GetName()] = true
	}
	if !got["alpha"] || !got["beta"] || got["gamma"] {
		t.Fatalf("items = %v, want alpha and beta only", got)
	}
}

func TestRegistryListServers_ListErrorIsWrapped(t *testing.T) {
	boom := errors.New("apiserver down")
	dyn := listServersFake()
	dyn.PrependReactor("list", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, boom
	})
	r := NewRegistry("local")
	r.Set("local", &Client{Dynamic: dyn})

	if _, err := r.ListServers(t.Context(), "local", "gameplane-games"); !errors.Is(err, boom) {
		t.Fatalf("ListServers err = %v, want it to wrap the list error", err)
	}
}

func TestRegistryInventoryRequiresOriginalClientAndScope(t *testing.T) {
	for _, verb := range []string{"get", "list"} {
		for _, scenario := range []string{"uid", "client", "management", "scope", "missing", "duplicate", "cancel"} {
			if verb == "get" && scenario == "duplicate" {
				continue
			}
			t.Run(verb+"/"+scenario, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				dyn := listServersFake()
				r := NewRegistry("local")
				client := &Client{Dynamic: dyn}
				r.SetWithUID("remote", "original", client)
				dyn.PrependReactor(verb, "gameservers", func(k8stesting.Action) (bool, runtime.Object, error) {
					row := listServersObj("games", "arena")
					switch scenario {
					case "uid":
						r.SetWithUID("remote", "changed", client)
					case "client":
						r.SetWithUID("remote", "original", &Client{Dynamic: dyn})
					case "management":
						r.SetManagement(&Client{Dynamic: dyn})
					case "scope":
						row.SetNamespace("private")
					case "missing":
						row.SetName("")
					case "cancel":
						cancel()
					}
					if verb == "get" {
						return true, row, nil
					}
					list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*row}}
					if scenario == "duplicate" {
						list.Items = append(list.Items, *row)
					}
					return true, list, nil
				})
				if verb == "get" {
					if row, err := r.GetServer(ctx, "remote", "games", "arena"); err == nil || row != nil {
						t.Fatal("returned an unverified lookup")
					}
				} else if rows, err := r.ListServers(ctx, "remote", "games"); err == nil || rows != nil {
					t.Fatal("returned an unverified list")
				}
			})
		}
	}
}

func TestRegistryRequiresConcreteNamespace(t *testing.T) {
	dyn := listServersFake(listServersObj("private", "arena"))
	r := NewRegistry("local")
	r.Set("local", &Client{Dynamic: dyn})
	for _, ns := range []string{"", "*"} {
		if _, err := r.ListServers(t.Context(), "local", ns); err == nil {
			t.Fatalf("accepted list namespace %q", ns)
		}
		if _, err := r.GetServer(t.Context(), "local", ns, "arena"); err == nil {
			t.Fatalf("accepted lookup namespace %q", ns)
		}
	}
	if len(dyn.Actions()) > 0 {
		t.Fatal("namespace-wide lookup reached the workload")
	}
}

func TestWalkInventoryRejectsIncompleteSnapshots(t *testing.T) {
	for _, scenario := range []string{"complete", "unversioned", "truncated", "changed", "cycle", "nil", "uid", "namespace", "wrong-name", "stop"} {
		t.Run(scenario, func(t *testing.T) {
			calls, rows := 0, 0
			read := func(ctx context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
				calls++
				if ctx.Err() != nil || opts.Limit != 12 || calls > 3 {
					t.Fatalf("unexpected list call %d %+v", calls, opts)
				}
				page := &unstructured.UnstructuredList{}
				if scenario != "unversioned" {
					page.SetResourceVersion("71")
				}
				switch opts.Continue {
				case "":
					row := listServersObj("games", "alpha")
					row.SetUID("existing")
					page.Items = append(page.Items, *row)
					page.SetContinue("first")
				case "first":
					page.SetContinue("second")
				case "second":
					row := listServersObj("games", "beta")
					switch scenario {
					case "truncated":
						remaining := int64(1)
						page.SetRemainingItemCount(&remaining)
					case "changed":
						page.SetResourceVersion("72")
					case "cycle":
						page.SetContinue("first")
					case "nil":
						return nil, nil
					case "uid":
						row.SetUID("existing")
					case "namespace":
						row.SetNamespace("other")
					case "wrong-name":
						row.SetName("*")
					}
					page.Items = append(page.Items, *row)
				default:
					t.Fatalf("unexpected continuation %+v", opts)
				}
				return page, nil
			}
			done, err := WalkInventory(t.Context(), "games", 12, read, func(*unstructured.Unstructured) bool {
				rows++
				return scenario != "stop"
			})
			switch scenario {
			case "complete", "unversioned":
				if !done || err != nil || rows != 2 || calls != 3 {
					t.Fatalf("walked %d/%d: %v", rows, calls, err)
				}
			case "stop":
				if done || err != nil || calls != 1 || rows != 1 {
					t.Fatalf("failed to stop: %d/%d: %v", rows, calls, err)
				}
			default:
				if done || err == nil {
					t.Fatal("inventory marked complete")
				}
			}
		})
	}
}
