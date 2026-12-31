//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
)

// featureClustersTLSKubeconfig is cluster B's kubeconfig with verified TLS,
// which a standalone panel requires: the docker-network address, checked
// against the node name in the server certificate.
func featureClustersTLSKubeconfig(t *testing.T, ip string) string {
	t.Helper()
	name := clusterBKindName()
	raw, err := exec.CommandContext(t.Context(), "kind", "get", "kubeconfig", "--internal", "--name", name).Output()
	if err != nil {
		t.Fatalf("kind get kubeconfig: %v", exitErr(err))
	}
	cfg, err := clientcmd.Load(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cfg.Clusters {
		c.Server, c.TLSServerName = "https://"+ip+":6443", name+"-control-plane"
	}
	out, err := clientcmd.Write(*cfg)
	if err != nil {
		t.Fatal("could not encode the remote kubeconfig")
	}
	return string(out)
}

// featureClustersPanelUser creates a panel user and signs in to the same
// standalone panel.
func featureClustersPanelUser(t *testing.T, p *standalonePanel, admin *APIClient, role string) (*APIClient, string) {
	t.Helper()
	username, password, id := envInstance.CreateUser(t, admin, role, "fc-panel")
	user := &APIClient{BaseURL: admin.BaseURL, HTTP: &http.Client{Jar: newInsecureCookieJar(), Timeout: admin.HTTP.Timeout}}
	var login struct {
		CSRF string `json:"csrf"`
	}
	p.decode(p.expect(user, http.MethodPost, "/auth/login", map[string]string{"username": username, "password": password}, http.StatusOK), &login)
	user.CSRF = login.CSRF
	return user, id
}

func TestFeatureClusters_StandalonePanel(t *testing.T) {
	t.Parallel()
	remote := featureClustersEnvB(t)
	suffix := featureClustersSuffix()
	ip := gatewayNodeIP(t, clusterBKindName())

	// The allowlist names unsafe ranges on purpose: it must not permit them.
	p := &standalonePanel{t: t, password: recoveryRandom(t), extraSets: []string{
		"api.remoteAllowedCIDRs[1]=127.0.0.0/8", "api.remoteAllowedCIDRs[2]=169.254.0.0/16",
		"api.remoteAllowedCIDRs[3]=0.0.0.0/8", "api.remoteAllowedCIDRs[4]=224.0.0.0/4",
		"api.remoteAllowedCIDRs[5]=::1/128",
	}}
	p.install(ip + "/32")
	p.bootstrapAdmin()
	admin := p.login()
	defer admin.Close()

	unsafe := []string{"127.0.0.1", "[::1]", "169.254.169.254", "0.0.0.0", "224.0.0.1"}
	t.Run("unsafe cluster destinations are refused despite the allowlist", func(t *testing.T) {
		for _, host := range append(unsafe, "10.255.255.1") {
			featureClustersExpect(t, admin, http.MethodPost, "/clusters", map[string]any{"name": standaloneCluster,
				"displayName": "Refused", "kubeconfig": standaloneKubeconfig(t, "https://"+host, standaloneAccount{token: "unused"}, false)},
				http.StatusBadRequest)
		}
		p.requireNoClusters(admin)
	})

	featureClustersPostCluster(t, admin, standaloneCluster, featureClustersTLSKubeconfig(t, ip))
	p.waitHealthy(admin)

	t.Run("unsafe and unlisted gateway URLs are refused", func(t *testing.T) {
		ca := newGatewayTestCA(t)
		leaf := ca.issue(t, gatewayTestPeer, "")
		path := "/clusters/" + standaloneCluster + "/gateway"
		for _, host := range append(unsafe, "10.255.255.1") {
			featureClustersExpect(t, admin, http.MethodPut, path,
				featureClustersGatewayBody("https://"+host+":8443", ca, leaf), http.StatusBadRequest)
		}
		featureClustersExpect(t, admin, http.MethodPut, path, featureClustersGatewayBody("https://"+ip+":8443", ca, leaf), http.StatusNoContent)
		featureClustersExpect(t, admin, http.MethodDelete, path, nil, http.StatusNoContent)
	})

	query := "?cluster=" + standaloneCluster
	name := "fc-sa-" + suffix
	source := map[string]any{"name": name, "type": "upload", "allow": []string{name}}
	install := map[string]string{"name": name, "source": name, "module": name, "version": "1.0.0"}
	t.Run("servers and modules without a selected cluster are refused", func(t *testing.T) {
		tmpl := featureClustersCreate(t, remote, gameTemplateGVR, "GameTemplate", name, nil, newBusyboxTemplate(name).Object["spec"].(map[string]any))
		server := map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": "GameServer",
			"metadata": map[string]any{"name": name, "namespace": featureClustersNS},
			"spec":     map[string]any{"templateRef": map[string]any{"name": tmpl.GetName()}}}
		resp, raw, err := admin.Post("/servers", server)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Fatalf("server without a cluster: status=%d body=%s", resp.StatusCode, raw)
		}
		featureClustersExpect(t, admin, http.MethodPost, "/modules/sources", source, http.StatusBadRequest)
		featureClustersExpect(t, admin, http.MethodPost, "/modules", install, http.StatusBadRequest)
		for _, env := range []*Env{envInstance, remote} {
			_, err := env.Dyn.Resource(gameServerGVR).Namespace(featureClustersNS).Get(t.Context(), name, metav1.GetOptions{})
			if !apierrors.IsNotFound(err) {
				t.Fatalf("refused server exists: %v", err)
			}
		}
		// Control: the same body is accepted for a selected cluster.
		featureClustersExpect(t, admin, http.MethodPost, "/servers"+query, server, http.StatusCreated)
		t.Cleanup(func() {
			_ = remote.Dyn.Resource(gameServerGVR).Namespace(featureClustersNS).Delete(context.Background(), name, metav1.DeleteOptions{})
		})
	})

	reader, readerID := featureClustersPanelUser(t, p, admin, "viewer")
	moduleGone := func(t *testing.T, env *Env) {
		t.Helper()
		if _, err := env.Dyn.Resource(moduleGVR).Get(t.Context(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("module %s must not exist: %v", name, err)
		}
	}
	grant := func(t *testing.T, role string, permissions ...string) {
		t.Helper()
		createE2EWorkloadRole(t, admin, role, standaloneCluster, "*", permissions)
		assignE2EWorkloadRole(t, admin, readerID, role, standaloneCluster, "*")
	}
	reads := []string{"/modules" + query, "/modules/sources" + query, "/modules/catalog" + query}

	// Both subtests use this source, so it outlives them.
	t.Cleanup(func() {
		_ = remote.Dyn.Resource(moduleSourceGVR).Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	t.Run("module catalog needs a cluster-wide grant on the remote", func(t *testing.T) {
		featureClustersExpect(t, admin, http.MethodPost, "/modules/sources"+query, source, http.StatusCreated)
		for _, path := range reads {
			featureClustersExpect(t, reader, http.MethodGet, path, nil, http.StatusForbidden)
		}
		featureClustersExpect(t, reader, http.MethodPost, "/modules"+query, install, http.StatusForbidden)

		grant(t, "fc-read-"+suffix, "modules:read")
		for _, path := range reads {
			featureClustersExpect(t, reader, http.MethodGet, path, nil, http.StatusOK)
		}
		raw := featureClustersExpect(t, reader, http.MethodGet, "/modules/sources"+query, nil, http.StatusOK)
		var listed struct {
			Items []struct {
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
			} `json:"items"`
		}
		if err := json.Unmarshal(raw, &listed); err != nil || !featureClustersContains(raw, `"`+name+`"`) {
			t.Fatalf("remote source is not listed: %s (%v)", raw, err)
		}
		featureClustersExpect(t, reader, http.MethodPost, "/modules"+query, install, http.StatusForbidden)
		moduleGone(t, remote)
	})
	t.Run("module install lands on the selected cluster", func(t *testing.T) {
		grant(t, "fc-manage-"+suffix, "modules:read", "modules:manage")
		t.Cleanup(func() {
			_ = remote.Dyn.Resource(moduleGVR).Delete(context.Background(), name, metav1.DeleteOptions{})
		})
		featureClustersExpect(t, reader, http.MethodPost, "/modules"+query, install, http.StatusCreated)
		module, err := remote.Dyn.Resource(moduleGVR).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil || module.GetName() != name {
			t.Fatalf("module is not on the selected cluster: %v", err)
		}
		moduleGone(t, envInstance)
	})
}

// The Compose install must publish the dashboard on the loopback address only,
// and must not publish the API at all.
func TestFeatureClusters_ComposeBinding(t *testing.T) {
	t.Parallel()
	file, err := findRepoRel("deploy/standalone/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := exec.CommandContext(t.Context(), "docker", "compose", "-f", file, "config", "--format", "json").Output()
	if err != nil {
		t.Fatalf("docker compose config: %v", exitErr(err))
	}
	var config struct {
		Services map[string]struct {
			NetworkMode string `json:"network_mode"`
			Ports       []struct {
				HostIP string `json:"host_ip"`
			} `json:"ports"`
		} `json:"services"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	web := config.Services["web"]
	if len(web.Ports) == 0 {
		t.Fatal("the web service publishes no port")
	}
	for name, service := range config.Services {
		if service.NetworkMode == "host" || name != "web" && len(service.Ports) > 0 {
			t.Errorf("service %s is exposed on the host", name)
		}
		for _, port := range service.Ports {
			if port.HostIP != "127.0.0.1" {
				t.Errorf("service %s binds %q, want 127.0.0.1", name, port.HostIP)
			}
		}
	}
}
