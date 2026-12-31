//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

type featureClustersFleet struct {
	Items []struct {
		Target struct {
			Cluster string `json:"cluster"`
			Name    string `json:"name"`
			UID     string `json:"uid"`
		} `json:"target"`
	} `json:"items"`
	Partial bool `json:"partial"`
	Issues  []struct {
		Cluster string `json:"cluster"`
		Code    string `json:"code"`
	} `json:"issues"`
	TotalReturned int `json:"totalReturned"`
}

// uids returns the UIDs listed for name, keyed by cluster.
func (f featureClustersFleet) uids(name string) map[string]string {
	out := map[string]string{}
	for _, item := range f.Items {
		if item.Target.Name == name {
			out[item.Target.Cluster] = item.Target.UID
		}
	}
	return out
}

// featureClustersGetFleet retries while the per-account fleet limiter refuses.
func featureClustersGetFleet(t *testing.T, admin *APIClient, path string) featureClustersFleet {
	t.Helper()
	var out featureClustersFleet
	envInstance.Eventually(t, 30*time.Second, func() (bool, string) {
		resp, body, err := admin.Get(path)
		if err != nil {
			return false, err.Error()
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false, fmt.Sprintf("GET %s: status=%d body=%s", path, resp.StatusCode, body)
		}
		out = featureClustersFleet{}
		if err := json.Unmarshal(body, &out); err != nil {
			return false, err.Error()
		}
		return true, ""
	})
	return out
}

func TestFeatureClusters_FleetAcrossSites(t *testing.T) {
	t.Parallel()
	remote := featureClustersEnvB(t)
	admin := featureAdmin(t)
	suffix := featureClustersSuffix()
	cluster, broken, name := "fc-fleet-"+suffix, "fc-fleetbad-"+suffix, "fc-fleet-"+suffix
	unconfirmed := "fc-fleetanon-" + suffix
	featureClustersRegister(t, admin, cluster)

	// The same names on both sites, so only cluster and UID can tell them apart.
	want := map[string]map[string]string{"servers": {}, "backups": {}, "schedules": {}}
	for id, env := range map[string]*Env{"local": envInstance, cluster: remote} {
		server := featureClustersServer(t, env, name, nil)
		uid := string(server.GetUID())
		owner := map[string]any{"gameplane.local/access-server-uid": uid}
		ref := map[string]any{"name": name}
		backup := featureClustersCreate(t, env, backupGVR, "Backup", name, owner,
			map[string]any{"serverRef": ref, "strategy": "volume-snapshot"})
		schedule := featureClustersCreate(t, env, backupScheduleGVR, "BackupSchedule", name, owner,
			map[string]any{"serverRef": ref, "strategy": "volume-snapshot", "schedule": "0 2 * * *", "suspend": true})
		want["servers"][id] = uid
		want["backups"][id] = string(backup.GetUID())
		want["schedules"][id] = string(schedule.GetUID())
	}

	t.Run("combined totals list same-named objects of every site", func(t *testing.T) {
		for kind, expected := range want {
			var last featureClustersFleet
			envInstance.Eventually(t, time.Minute, func() (bool, string) {
				last = featureClustersGetFleet(t, admin, "/fleet/"+kind)
				got := last.uids(name)
				return got["local"] == expected["local"] && got[cluster] == expected[cluster],
					fmt.Sprintf("%s: got %v want %v", kind, got, expected)
			})
			if last.TotalReturned != len(last.Items) {
				t.Errorf("%s totalReturned=%d items=%d", kind, last.TotalReturned, len(last.Items))
			}
		}
	})
	t.Run("location filter narrows servers backups and schedules", func(t *testing.T) {
		for kind, expected := range want {
			for _, site := range []string{"local", cluster} {
				out := featureClustersGetFleet(t, admin, "/fleet/"+kind+"?cluster="+site)
				for _, item := range out.Items {
					if item.Target.Cluster != site {
						t.Fatalf("%s?cluster=%s returned an item of %s", kind, site, item.Target.Cluster)
					}
				}
				if got := out.uids(name)[site]; got != expected[site] {
					t.Errorf("%s?cluster=%s: uid %q want %q", kind, site, got, expected[site])
				}
			}
		}
	})
	t.Run("a site that cannot be listed labels the totals partial", func(t *testing.T) {
		if out := featureClustersGetFleet(t, admin, "/fleet/servers?cluster="+cluster); out.Partial {
			t.Fatalf("healthy site is already partial: %+v", out.Issues)
		}
		featureClustersPostCluster(t, admin, broken, featureClustersLimitedKubeconfig(t, remote, broken,
			rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"namespaces"}, Verbs: []string{"get"}}))
		featureClustersWaitPhase(t, admin, broken, "Healthy")
		envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
			out := featureClustersGetFleet(t, admin, "/fleet/servers")
			named := false
			for _, issue := range out.Issues {
				named = named || issue.Cluster == broken
			}
			return out.Partial && named && out.uids(name)[cluster] == want["servers"][cluster],
				fmt.Sprintf("partial=%v issues=%+v", out.Partial, out.Issues)
		})
	})
	t.Run("a site that cannot be identified labels the totals partial without its name", func(t *testing.T) {
		featureClustersPostCluster(t, admin, unconfirmed, featureClustersLimitedKubeconfig(t, remote, unconfirmed))
		envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
			out := featureClustersGetFleet(t, admin, "/fleet/servers")
			unnamed := false
			for _, issue := range out.Issues {
				if issue.Cluster == unconfirmed {
					t.Fatalf("issue names a site that was not identified: %+v", issue)
				}
				unnamed = unnamed || issue.Cluster == "" && issue.Code == "unavailable"
			}
			return out.Partial && unnamed && out.uids(name)[cluster] == want["servers"][cluster],
				fmt.Sprintf("partial=%v issues=%+v", out.Partial, out.Issues)
		})
	})
}

// featureClustersLimitedKubeconfig is cluster B behind a credential that can do
// only what the rules allow. Without rules it cannot even identify the site.
func featureClustersLimitedKubeconfig(t *testing.T, remote *Env, name string, rules ...rbacv1.PolicyRule) string {
	t.Helper()
	ctx := t.Context()
	accounts := remote.K8s.CoreV1().ServiceAccounts("gameplane-system")
	rbac := remote.K8s.RbacV1()
	meta := metav1.ObjectMeta{Name: name}
	if _, err := accounts.Create(ctx, &corev1.ServiceAccount{ObjectMeta: meta}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = accounts.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	if _, err := rbac.ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: meta, Rules: rules}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rbac.ClusterRoles().Delete(context.Background(), name, metav1.DeleteOptions{}) })
	if _, err := rbac.ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: meta,
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name},
		Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: name, Namespace: "gameplane-system"}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rbac.ClusterRoleBindings().Delete(context.Background(), name, metav1.DeleteOptions{}) })
	token, err := accounts.CreateToken(ctx, name, &authenticationv1.TokenRequest{}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := clientcmd.Load(podReachableKubeconfig(t, clusterBKindName()))
	if err != nil {
		t.Fatal(err)
	}
	for key := range cfg.AuthInfos {
		cfg.AuthInfos[key] = &clientcmdapi.AuthInfo{Token: token.Status.Token}
	}
	out, err := clientcmd.Write(*cfg)
	if err != nil {
		t.Fatal("could not encode the restricted kubeconfig")
	}
	return string(out)
}

func TestFeatureClusters_Inventory(t *testing.T) {
	t.Parallel()
	remote := featureClustersEnvB(t)
	admin := featureAdmin(t)
	suffix := featureClustersSuffix()
	cluster, broken := "fc-inv-"+suffix, "fc-invbad-"+suffix
	featureClustersRegister(t, admin, cluster)

	nodes, err := remote.K8s.CoreV1().Nodes().List(t.Context(), metav1.ListOptions{})
	if err != nil || len(nodes.Items) == 0 {
		t.Fatalf("list cluster B nodes: %v", err)
	}
	local, err := envInstance.K8s.CoreV1().Nodes().List(t.Context(), metav1.ListOptions{})
	if err != nil || len(local.Items) == 0 {
		t.Fatalf("list cluster A nodes: %v", err)
	}

	t.Run("cluster version and last check time are reported", func(t *testing.T) {
		version, err := remote.K8s.Discovery().ServerVersion()
		if err != nil {
			t.Fatal(err)
		}
		view := featureClustersWaitPhase(t, admin, cluster, "Healthy")
		if view.ServerVersion != version.GitVersion {
			t.Errorf("serverVersion=%q want %q", view.ServerVersion, version.GitVersion)
		}
		checked, err := time.Parse(time.RFC3339, view.LastCheckTime)
		if err != nil || time.Since(checked) > 10*time.Minute || time.Until(checked) > time.Minute {
			t.Errorf("lastCheckTime=%q is not a recent check (%v)", view.LastCheckTime, err)
		}
	})
	t.Run("node list and capacity come from the chosen cluster", func(t *testing.T) {
		var view struct {
			Nodes []struct {
				Name string `json:"name"`
				CPU  *struct {
					Capacity int64 `json:"capacity"`
				} `json:"cpu"`
				Memory *struct {
					Capacity int64 `json:"capacity"`
				} `json:"memory"`
			} `json:"nodes"`
			Total int `json:"total"`
		}
		raw := featureClustersExpect(t, admin, http.MethodGet, "/cluster?cluster="+cluster, nil, http.StatusOK)
		if err := json.Unmarshal(raw, &view); err != nil {
			t.Fatal(err)
		}
		if view.Total != len(nodes.Items) || len(view.Nodes) != len(nodes.Items) {
			t.Fatalf("total=%d listed=%d want %d", view.Total, len(view.Nodes), len(nodes.Items))
		}
		for _, node := range nodes.Items {
			found := false
			for _, got := range view.Nodes {
				if got.Name != node.Name {
					continue
				}
				found = got.CPU != nil && got.Memory != nil &&
					got.CPU.Capacity == node.Status.Capacity.Cpu().Value() &&
					got.Memory.Capacity == node.Status.Capacity.Memory().Value()
			}
			if !found {
				t.Errorf("node %s with its capacity is missing: %s", node.Name, raw)
			}
		}
		if featureClustersContains(raw, `"`+local.Items[0].Name+`"`) {
			t.Errorf("remote inventory names a local node: %s", raw)
		}
	})
	t.Run("a failed remote read is an error, not local data", func(t *testing.T) {
		featureClustersPostCluster(t, admin, broken,
			standaloneKubeconfig(t, "https://"+gatewayNodeIP(t, clusterBKindName())+":1", standaloneAccount{token: "unused"}, false))
		featureClustersWaitPhase(t, admin, broken, "Unhealthy")
		resp, raw, err := admin.Get("/cluster?cluster=" + broken)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode < http.StatusBadRequest || featureClustersContains(raw, local.Items[0].Name) {
			t.Fatalf("unreachable cluster answered status=%d body=%s", resp.StatusCode, raw)
		}
	})
}
