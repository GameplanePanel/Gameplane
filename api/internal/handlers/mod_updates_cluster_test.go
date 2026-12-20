package handlers

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

type clusterModLister struct {
	gotCluster string
	localCalls int
}

func (l *clusterModLister) GetJSON(context.Context, string, string, string, any) error {
	l.localCalls++
	return errors.New("local agent must not be queried")
}
func (l *clusterModLister) GetJSONForCluster(ctx context.Context, cluster, name, namespace, path string, out any) error {
	l.gotCluster = cluster
	bound, ok := rbac.BoundServerIdentity(ctx)
	if !ok || bound.UID != "uid-alpha" || name != "alpha" || namespace != "gameplane-games" || path != "/scoped/content/v1/mods" {
		return errors.New("unexpected target")
	}
	*out.(*[]installedMod) = []installedMod{}
	return nil
}

func remoteUpdatesRouter(t *testing.T, home *kube.Client, lister AgentModLister, replace bool) http.Handler {
	t.Helper()
	remote := updatesFixtureKube()
	seedWorkloadObjectIdentities(t, remote.Dynamic.(*dynamicfake.FakeDynamicClient))
	var afterAuth func()
	if replace {
		afterAuth = replaceAuthorizedModServer(t, remote)
	}
	clients := modClusterClients(home, remote)
	r := clusterContentRouter(t, clients, modRouteUser("remote", "servers:read"), afterAuth)
	MountModUpdatesWithRegistry(r, clients, fakeSet{p: &fakeVersionsProvider{}}, lister)
	return r
}

func TestModUpdatesRoutesAgentAndTemplateToRemoteCluster(t *testing.T) {
	lister := &clusterModLister{}
	router := remoteUpdatesRouter(t, fakeKubeClient(), lister, false)
	response := do(t, router, http.MethodGet, "/servers/alpha/mods/updates?cluster=remote", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
	if lister.gotCluster != "remote" || lister.localCalls != 0 {
		t.Fatalf("agent selection = %+v", lister)
	}
}

func TestModUpdatesRemoteCannotUseLocalOnlyAgent(t *testing.T) {
	router := remoteUpdatesRouter(t, updatesFixtureKube(), &fakeModLister{}, false)
	response := do(t, router, http.MethodGet, "/servers/alpha/mods/updates?cluster=remote", nil)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", response.Code)
	}
}

func TestModUpdatesRejectsTemplateLookupForReplacementServer(t *testing.T) {
	lister := &clusterModLister{}
	router := remoteUpdatesRouter(t, fakeKubeClient(), lister, true)
	response := do(t, router, http.MethodGet, "/servers/alpha/mods/updates?cluster=remote", nil)
	if response.Code != http.StatusNotFound || lister.gotCluster != "" || lister.localCalls != 0 {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
}
