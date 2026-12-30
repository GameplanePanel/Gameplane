package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// publishRefusal is the part of server.dns.publish_forbidden that a client
// without problem+json support receives.
const publishRefusal = "requires the dns:publish permission for that zone"

func publishTestZone(zone string) *unstructured.Unstructured {
	obj := dnsFxProviderZone(zone, "cloudflare")
	obj.SetUID(types.UID("uid-" + zone))
	return obj
}

func connectTestZones(t *testing.T, k *kube.Client, zones ...string) {
	t.Helper()
	for _, zone := range zones {
		if _, err := k.Dynamic.Resource(kube.GVRDNSZone).Create(t.Context(), publishTestZone(zone), metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

func setTestHostname(t *testing.T, obj *unstructured.Unstructured, name string) {
	t.Helper()
	if name == "" {
		unstructured.RemoveNestedField(obj.Object, "spec", "networking", "hostname")
		return
	}
	if err := unstructured.SetNestedField(obj.Object, name, "spec", "networking", "hostname"); err != nil {
		t.Fatal(err)
	}
}

func (f *initialContentFixture) grantDNSZones(t *testing.T, zones ...string) {
	t.Helper()
	// PostgreSQL requires the permission before its selected targets.
	f.grant(t, dnsPublishKey)
	for _, zone := range zones {
		if _, err := f.rt.Store.DB.ExecContext(t.Context(), "INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES ('inline-manager',?,?)", dnsPublishKey, "uid-"+zone); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDNSZoneOfPicksTheLongestZoneOnALabelBoundary(t *testing.T) {
	zones := []unstructured.Unstructured{
		*publishTestZone("example.com"), *publishTestZone("games.example.com"), *publishTestZone("Upper.Test."),
	}
	for name, want := range map[string]string{
		"play.example.com":       "example.com",
		"example.com":            "example.com",
		"a.games.example.com":    "games.example.com",
		"games.example.com":      "games.example.com",
		"notgames.example.com":   "example.com",
		"notexample.com":         "",
		"example.com.other.test": "",
		"PLAY.upper.test.":       "Upper.Test.",
	} {
		got := ""
		if zone := dnsZoneOf(name, zones); zone != nil {
			got = strAt(zone, "spec", "zone")
		}
		if got != want {
			t.Errorf("zone of %q = %q, want %q", name, got, want)
		}
	}
}

// Broad write access changes a server's hostname, but publishing a new name in
// a connected zone also needs dns:publish for that zone.
func TestPublishingANameNeedsItsZone(t *testing.T) {
	for _, tc := range []struct {
		name       string
		zones      []string // selected zones, none means no grant
		admin      bool
		have, want string
		off        bool // the save turns publication off
		status     int
	}{
		{name: "no permission", want: "play.example.com", status: http.StatusForbidden},
		{name: "zone apex", want: "example.com", status: http.StatusForbidden},
		{name: "selected zone", zones: []string{"example.com"}, want: "play.example.com", status: http.StatusOK},
		{name: "another zone selected", zones: []string{"other.test"}, want: "play.example.com", status: http.StatusForbidden},
		{name: "parent of the zone selected", zones: []string{"example.com"}, want: "a.games.example.com", status: http.StatusForbidden},
		{name: "admin role", admin: true, want: "play.example.com", status: http.StatusOK},
		{name: "outside every zone", want: "play.elsewhere.test", status: http.StatusOK},
		{name: "published name unchanged", have: "play.example.com", want: "play.example.com", status: http.StatusOK},
		{name: "published name replaced", have: "play.example.com", want: "www.example.com", status: http.StatusForbidden},
		{name: "published name cleared", have: "play.example.com", status: http.StatusOK},
		{name: "publication off", want: "play.example.com", off: true, status: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := resourceDefaultsFixture(t)
			connectTestZones(t, f.k, "example.com", "games.example.com", "other.test")
			setTestHostname(t, f.src, tc.have)
			f.persistSource(t)
			if len(tc.zones) > 0 {
				f.grantDNSZones(t, tc.zones...)
			}
			if tc.admin {
				bindAccountActor(t, f.rt.Store, f.u, "admin")
			}
			next := f.src.DeepCopy()
			setTestHostname(t, next, tc.want)
			if tc.off {
				if err := unstructured.SetNestedField(next.Object, false, "spec", "networking", "dns", "publish"); err != nil {
					t.Fatal(err)
				}
			}
			rr := doWithUser(t, f.router, http.MethodPut, "/servers/arena", next, f.u)
			if rr.Code != tc.status {
				t.Fatalf("got %d %s, want %d", rr.Code, rr.Body, tc.status)
			}
			if tc.status == http.StatusForbidden && !strings.Contains(rr.Body.String(), publishRefusal) {
				t.Fatalf("refused for another reason: %s", rr.Body)
			}
		})
	}
}

// Turning publication back on publishes the name again, so it is checked too.
func TestTurningPublicationOnNeedsTheZone(t *testing.T) {
	f := resourceDefaultsFixture(t)
	connectTestZones(t, f.k, "example.com")
	setTestHostname(t, f.src, "play.example.com")
	if err := unstructured.SetNestedField(f.src.Object, false, "spec", "networking", "dns", "publish"); err != nil {
		t.Fatal(err)
	}
	f.persistSource(t)
	next := f.src.DeepCopy()
	unstructured.RemoveNestedField(next.Object, "spec", "networking", "dns", "publish")
	if rr := doWithUser(t, f.router, http.MethodPut, "/servers/arena", next, f.u); rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), publishRefusal) {
		t.Fatalf("got %d %s, want 403", rr.Code, rr.Body)
	}
}

// Without an answer about the zones a save must not publish anything. A
// cluster whose API account may not read zones has no DNS layer.
func TestPublishingANameWhenZonesCannotBeRead(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		status int
	}{
		"unavailable": {errors.New("secret detail"), http.StatusServiceUnavailable},
		"no layer":    {apierrors.NewForbidden(kube.GVRDNSZone.GroupResource(), "", errors.New("denied")), http.StatusOK},
		"no CRD":      {apierrors.NewNotFound(kube.GVRDNSZone.GroupResource(), ""), http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			f := resourceDefaultsFixture(t)
			f.k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "dnszones", func(ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, tc.err
			})
			next := f.src.DeepCopy()
			setTestHostname(t, next, "play.example.com")
			rr := doWithUser(t, f.router, http.MethodPut, "/servers/arena", next, f.u)
			if rr.Code != tc.status || strings.Contains(rr.Body.String(), "secret detail") {
				t.Fatalf("got %d %s, want %d", rr.Code, rr.Body, tc.status)
			}
		})
	}
}

// The registered identity of a remote cluster may lack access while DNS is on
// there, so a refusal does not mean that the cluster has no zones.
func TestDeniedZonesOnARemoteClusterAreAnError(t *testing.T) {
	k := fakeKubeClient()
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "dnszones", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(kube.GVRDNSZone.GroupResource(), "", errors.New("denied"))
	})
	if zones, err := listDNSZones(t.Context(), k, scope.DefaultCluster); err != nil || len(zones) != 0 {
		t.Fatalf("home cluster: %v %v, want no zones", zones, err)
	}
	if _, err := listDNSZones(t.Context(), k, "remote"); !apierrors.IsForbidden(err) {
		t.Fatalf("remote cluster: %v, want the refusal", err)
	}
	server := fleetObject("GameServer", scope.DefaultNamespace, "arena", "")
	setTestHostname(t, server, "play.example.com")
	if err := validateDNSName(t.Context(), k, "remote", scope.DefaultNamespace, server, nil); !errors.Is(err, errDNSZonesUnavailable) {
		t.Fatalf("remote save: %v, want unavailable", err)
	}
	if err := validateDNSName(t.Context(), k, "remote", scope.DefaultNamespace, server, server); err != nil {
		t.Fatalf("remote save with the name unchanged: %v", err)
	}
}

// An admin may publish anywhere, so unreadable zones do not stop them.
func TestAdminSavesANameWhenZonesCannotBeRead(t *testing.T) {
	f := resourceDefaultsFixture(t)
	bindAccountActor(t, f.rt.Store, f.u, "admin")
	f.k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "dnszones", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("unavailable")
	})
	next := f.src.DeepCopy()
	setTestHostname(t, next, "play.example.com")
	if rr := doWithUser(t, f.router, http.MethodPut, "/servers/arena", next, f.u); rr.Code != http.StatusOK {
		t.Fatalf("got %d %s, want 200", rr.Code, rr.Body)
	}
}

func TestCreatingAServerWithANameNeedsItsZone(t *testing.T) {
	for _, granted := range []bool{false, true} {
		f := newInitialContentFixture(t)
		connectTestZones(t, f.k, "example.com")
		setTestHostname(t, f.src, "play.example.com")
		if granted {
			f.grantDNSZones(t, "example.com")
		}
		f.create(t, granted)
	}
}

// A restore into a new server brings its source's name back. A clone would
// publish the same name from a second server, so it needs the permission.
func TestRestoreKeepsAPublishedNameAndCloneNeedsTheZone(t *testing.T) {
	f := newInitialContentFixture(t)
	connectTestZones(t, f.k, "example.com")
	f.src.SetAnnotations(map[string]string{packDestinationUID: "other", packDestinationName: "approved", modpackAdoptedAnnotation: "true"})
	pack, ok := f.src.Object["spec"].(map[string]any)["modpack"].(map[string]any)
	if !ok {
		t.Fatal("fixture source has no modpack")
	}
	pack["backupFirst"], pack["requestId"] = true, strings.Repeat("e", 32)
	setTestHostname(t, f.src, "play.example.com")
	f.persistSource(t)
	f.requireCSI(t, "allowed")

	rr := doWithUser(t, f.router, http.MethodPost, "/servers/arena:clone", map[string]any{"newName": "copy"}, f.u)
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), publishRefusal) {
		t.Fatalf("clone %d %s, want 403", rr.Code, rr.Body)
	}
	f.requireCopy(t, false)
}

// The role editor offers the connected zones of the chosen cluster.
func TestRoleOptionsListConnectedZones(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	remote, _ := reg.Get("remote")
	connectTestZones(t, remote, "example.com", "other.test")
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	rr := rawBindingRequest(t, router, http.MethodGet, "/scope-roles/options"+query, nil)
	var opts scopeOptions
	if err := json.Unmarshal(rr.Body.Bytes(), &opts); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("options: %d %s", rr.Code, rr.Body)
	}
	for _, zone := range []string{"example.com", "other.test"} {
		if !slices.Contains(opts.Selections[dnsPublishKey], fleetTargetOption{ID: "uid-" + zone, Name: zone}) {
			t.Errorf("zone %s missing from %+v", zone, opts.Selections[dnsPublishKey])
		}
	}
	for id, want := range map[string]int{"uid-example.com": http.StatusOK, "uid-gone.test": http.StatusBadRequest} {
		body := map[string]any{"operation": "create", "name": "publisher", "permissions": []string{"servers:read", dnsPublishKey}, "selections": map[string][]string{dnsPublishKey: {id}}}
		if rr := rawBindingRequest(t, router, http.MethodPost, "/scope-roles/preview"+query, body); rr.Code != want {
			t.Errorf("preview with %s: %d %s, want %d", id, rr.Code, rr.Body, want)
		}
	}
}
