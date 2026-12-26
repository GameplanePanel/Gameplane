package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/util/flowcontrol"
)

const pagedServerURL = "/fleet/servers?cluster=local&namespace=" + scope.DefaultNamespace

// Advance client-go's actual token bucket without sleeping the CI runner.
type fleetLimiterClock struct{ now time.Time }

func (c *fleetLimiterClock) Now() time.Time                  { return c.now }
func (c *fleetLimiterClock) Since(t time.Time) time.Duration { return c.now.Sub(t) }
func (c *fleetLimiterClock) Sleep(d time.Duration)           { c.now = c.now.Add(d) }

func TestFleetBatchesVerificationAcrossRateLimitedPages(t *testing.T) {
	for _, size := range []int{199, 200, 201, 500, 2000} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			home := fleetTestClient()
			start := time.Unix(1, 0)
			clock := &fleetLimiterClock{now: start}
			bucket := flowcontrol.NewTokenBucketRateLimiterWithClock(rest.DefaultQPS, rest.DefaultBurst, clock)
			var mu sync.Mutex
			var lists, gets, scans int
			cursors := map[string]int{}
			home.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("*", "gameservers", func(action clienttesting.Action) (bool, runtime.Object, error) {
				mu.Lock()
				defer mu.Unlock()
				bucket.Accept()
				if clock.Since(start) > fleetScopeTimeout {
					return true, nil, context.DeadlineExceeded
				}
				if action.GetVerb() == "get" {
					gets++
					return true, nil, errors.New("unexpected individual server read")
				}
				opts := action.(interface{ GetListOptions() metav1.ListOptions }).GetListOptions()
				if opts.Limit != fleetPageSize || action.GetNamespace() != scope.DefaultNamespace {
					return true, nil, fmt.Errorf("unbounded inventory request: %+v", opts)
				}
				lists++
				offset := 0
				if opts.Continue == "" {
					scans++
				} else {
					var ok bool
					offset, ok = cursors[opts.Continue]
					if !ok {
						return true, nil, errors.New("unrecognized or reused cursor")
					}
					delete(cursors, opts.Continue)
				}
				list := &unstructured.UnstructuredList{}
				end := min(offset+fleetPageSize, size)
				for i := offset; i < end; i++ {
					name := fmt.Sprintf("arena-%04d", i)
					row := fleetObject("GameServer", scope.DefaultNamespace, name, "uid-"+name)
					list.Items = append(list.Items, *row)
				}
				if end < size {
					key := fmt.Sprintf("scan-%d-offset-%d", scans, end)
					cursors[key] = end
					list.SetContinue(key)
				}
				return true, list, nil
			})
			user := inventoryUser("local", scope.DefaultNamespace, "servers:read")
			got := readFleetAs[fleetResource](t, clusterTestRegistry(home), user, pagedServerURL)
			want := 2 * ((size + fleetPageSize - 1) / fleetPageSize)
			if got.Partial || len(got.Issues) != 0 || len(got.Items) != size || gets != 0 || lists != want || scans != 2 || len(cursors) != 0 || clock.Since(start) > fleetScopeTimeout {
				t.Fatalf("returned=%d partial=%t issues=%v gets=%d lists=%d scans=%d wait=%v", len(got.Items), got.Partial, got.Issues, gets, lists, scans, clock.Since(start))
			}
			for i, item := range got.Items {
				name := fmt.Sprintf("arena-%04d", i)
				if item.Target.Name != name || item.Target.UID != "uid-"+name || string(item.Resource.GetUID()) != item.Target.UID {
					t.Fatalf("unexpected identity at %d: %+v", i, item.Target)
				}
			}
		})
	}
}

func TestFleetStopsOnAnIncompleteVerificationCursor(t *testing.T) {
	const ns = scope.DefaultNamespace
	for _, kind := range []string{"missing", "repeated", "endless", "duplicate", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			first := fleetObject("GameServer", ns, "alpha", "uid-a")
			home := fleetTestClient(first, fleetObject("GameServer", ns, "bravo", "uid-b"))
			calls := 0
			home.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
				calls++
				if calls == 1 {
					return false, nil, nil
				}
				list := &unstructured.UnstructuredList{}
				if calls == 2 {
					list.Items = []unstructured.Unstructured{*first}
				}
				switch kind {
				case "missing":
					remaining := int64(1)
					list.SetRemainingItemCount(&remaining)
				case "repeated":
					list.SetContinue("next")
				case "endless":
					list.SetContinue(strconv.Itoa(calls))
				case "duplicate":
					list.Items = append(list.Items, *first)
				case "oversized":
					list.Items = make([]unstructured.Unstructured, fleetPageSize+1)
					for i := range list.Items {
						list.Items[i] = *first
					}
				}
				return true, list, nil
			})
			got := readFleetAs[fleetResource](t, clusterTestRegistry(home), inventoryUser("local", ns, "servers:read"), pagedServerURL)
			wantCalls, wantItems, code := 2, 1, "limit"
			switch kind {
			case "duplicate":
				wantItems, code = 0, "unavailable"
			case "oversized":
				wantItems = 0
			case "repeated":
				wantCalls = 3
			case "endless":
				wantCalls += fleetPageLimit - 1
			}
			if !got.Partial || len(got.Issues) != 1 || got.Issues[0].Code != code || calls != wantCalls || len(got.Items) != wantItems {
				t.Fatalf("verification cursor made %d calls and returned %+v", calls, got)
			}
		})
	}
}

func TestFleetVerificationReportsFailuresOnlyForVisibleScopes(t *testing.T) {
	const secret = "private upstream failure"
	first := fleetObject("GameServer", scope.DefaultNamespace, "a", "uid-a")
	second := fleetObject("GameServer", scope.DefaultNamespace, "b", "uid-b")
	for _, tc := range []struct {
		name                  string
		visible, fail, single bool
	}{
		{"admin-second-list", true, true, false},
		{"admin-point-read", true, true, true},
		{"hidden-error", false, true, false},
		{"filtered-empty", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []runtime.Object{first.DeepCopy()}
			if !tc.single {
				rows = append(rows, second.DeepCopy())
			}
			home := fleetTestClient(rows...)
			var calls int
			home.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("*", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
				calls++
				if calls == 2 && tc.fail {
					return true, nil, errors.New(secret)
				}
				return false, nil, nil
			})
			user := &auth.User{ID: 42}
			if tc.visible {
				user.Role = "admin"
			}
			got := readFleetAs[fleetResource](t, clusterTestRegistry(home), user, pagedServerURL)
			if calls != 2 || len(got.Items) != 0 || got.Partial != tc.visible {
				t.Fatalf("calls=%d, result=%+v", calls, got)
			}
			if !tc.visible {
				if len(got.Scopes) != 0 || len(got.Issues) != 0 {
					t.Fatalf("disclosed invisible scope: %+v", got)
				}
				return
			}
			if len(got.Scopes) != 1 || len(got.Issues) != 1 || got.Issues[0].Cluster != "local" || got.Issues[0].Namespace != scope.DefaultNamespace || got.Issues[0].Code != "unavailable" || strings.Contains(got.Issues[0].Message, secret) {
				t.Fatalf("unreported or unsafe verification error: %+v", got)
			}
		})
	}
}

func TestFleetVerificationMatchesIdentitiesAcrossMovingPages(t *testing.T) {
	const ns = scope.DefaultNamespace
	a := fleetObject("GameServer", ns, "a", "uid-a")
	b := fleetObject("GameServer", ns, "b", "uid-b")
	c := fleetObject("GameServer", ns, "c", "uid-c")
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("last-page-fails-%t", fail), func(t *testing.T) {
			home := fleetTestClient()
			var scans, lists int
			home.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(action clienttesting.Action) (bool, runtime.Object, error) {
				lists++
				opts := action.(interface{ GetListOptions() metav1.ListOptions }).GetListOptions()
				list := &unstructured.UnstructuredList{}
				switch opts.Continue {
				case "":
					scans++
					if scans == 1 {
						list.Items = []unstructured.Unstructured{*a, *b}
						list.SetContinue("first")
					} else {
						list.Items = []unstructured.Unstructured{*fleetObject("GameServer", ns, "00", "inserted"), *a}
						list.SetContinue("fresh")
					}
				case "first":
					list.Items = []unstructured.Unstructured{*c}
				case "fresh":
					if fail {
						return true, nil, errors.New("transient lookup")
					}
					list.Items = []unstructured.Unstructured{*fleetObject("GameServer", ns, "b", "replacement"), *c}
				default:
					return true, nil, errors.New("unexpected continuation")
				}
				return true, list, nil
			})
			got := readFleetAs[fleetResource](t, clusterTestRegistry(home), inventoryUser("local", ns, "servers:read"), pagedServerURL)
			if scans != 2 || lists != 4 || got.Partial != fail || len(got.Items) == 0 || got.Items[0].Target.UID != "uid-a" {
				t.Fatalf("scans=%d lists=%d result=%+v", scans, lists, got)
			}
			if fail {
				if len(got.Items) != 1 || len(got.Issues) != 1 || got.Issues[0].Code != "unavailable" {
					t.Fatalf("incomplete verification: %+v", got)
				}
			} else if len(got.Items) != 2 || got.Items[1].Target.UID != "uid-c" || len(got.Issues) != 0 {
				t.Fatalf("included a replacement or missed a moved row: %+v", got)
			}
		})
	}
}
