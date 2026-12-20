package serveraccess

import "testing"

func TestCredentialReserved(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		labels     map[string]string
		want       bool
	}{
		{"server-input", "", nil, false},
		{"server-input", "Opaque", nil, false},
		{"server-input", "kubernetes.io/basic-auth", nil, false},
		{"server-input", "kubernetes.io/service-account-token", nil, true},
		{"server-input", "kubernetes.io/ssh-auth", nil, true},
		{"server-input", "kubernetes.io/tls", nil, true},
		{"server-input", "kubernetes.io/dockerconfigjson", nil, true},
		{"server-input", "bootstrap.kubernetes.io/token", nil, true},
		{"gameplane-sftp-host-key", "", nil, true},
		{"gameplane-sftp-service-token", "", nil, true},
		{"custom-host-key", "", nil, true},
		{"server-input", "", map[string]string{"gameplane.local/managed-by": "gameplane-api"}, true},
		{"server-input", "", map[string]string{"gameplane.local/managed-by": "user"}, false},
		{"server-input", "", map[string]string{"gameplane.io/dns-credentials": "cloudflare"}, true},
	} {
		if CredentialReserved(tc.name, tc.kind, tc.labels, "", "custom-host-key") != tc.want {
			t.Fatalf("reserved credential mismatch %+v", tc)
		}
	}
	for _, key := range []string{"cluster-kubeconfig", "notification-sink", "auth-provider", "mod-registry", "agent-gateway-credentials", "curseforge-key-copy", "backup-destination"} {
		if !CredentialReserved("server-input", "Opaque", map[string]string{"gameplane.local/" + key: "legacy-name"}) {
			t.Errorf("unprotected legacy credential label %q", key)
		}
	}
}

func TestServerCredentialReserved(t *testing.T) {
	for _, suffix := range []string{"agent-tls", "config", "files", "rcon", "curseforge-key"} {
		if !ServerCredentialReserved("arena", "arena-"+suffix) || ServerCredentialReserved("arena", "arena-"+suffix+"-user") {
			t.Errorf("server credential classification for %q", suffix)
		}
	}
	if ServerCredentialReserved("arena", "arena-tunnel-auth") {
		t.Fatal("tunnel purpose must be checked separately")
	}
}

func TestManagedRegistrySecretAllowed(t *testing.T) {
	const name = "gameplane-modreg-curseforge"
	const registry, manager = "gameplane.local/mod-registry", "gameplane.local/managed-by"
	labels := map[string]string{registry: "true", manager: "gameplane-api", "example.com/team": "staff"}
	for _, tc := range []struct {
		name, typ           string
		labels, annotations map[string]string
		owners              int
		want                bool
	}{
		{name, "Opaque", labels, nil, 0, true},
		{name, "", map[string]string{registry: "true"}, nil, 0, true},
		{name, "", nil, nil, 0, false},
		{name, "", map[string]string{registry: "false"}, nil, 0, false},
		{name, "", map[string]string{registry: "true", manager: "other"}, nil, 0, false},
		{name, "", map[string]string{registry: "true", manager: ""}, nil, 0, false},
		{name, "kubernetes.io/basic-auth", labels, nil, 0, false},
		{name, "example.com/custom", labels, nil, 0, false},
		{name, "", labels, nil, 1, false},
		{name, "", labels, map[string]string{"gameplane.local/rcon-server-old": ""}, 0, false},
		{"gameplane-sftp-service-token", "", labels, nil, 0, false},
		{"custom-host", "", labels, nil, 0, false},
	} {
		if ManagedRegistrySecretAllowed(tc.name, tc.typ, tc.labels, tc.annotations, tc.owners, "custom-host") != tc.want {
			t.Errorf("unexpected registry credential eligibility for %+v", tc)
		}
	}
	if labels[registry] != "true" || labels[manager] != "gameplane-api" {
		t.Fatal("changed the observed Secret labels")
	}
	for _, marker := range []string{"gameplane.local/cluster-kubeconfig", "gameplane.local/notification-sink",
		"gameplane.local/auth-provider", "gameplane.local/agent-gateway-credentials", "gameplane.local/curseforge-key-copy",
		"gameplane.local/backup-destination", "gameplane.io/dns-credentials"} {
		labels[marker] = "legacy"
		if ManagedRegistrySecretAllowed(name, "Opaque", labels, nil, 0) {
			t.Errorf("accepted conflicting purpose %q", marker)
		}
		delete(labels, marker)
	}
}

func TestProviderSecretAllowed(t *testing.T) {
	for _, tc := range []struct {
		name, typ           string
		labels, annotations map[string]string
		owners              int
		want                bool
	}{
		{"app", "Opaque", nil, nil, 0, true},
		{"app", "kubernetes.io/basic-auth", nil, map[string]string{"example.com/metadata": "value"}, 0, true},
		{"app", "", nil, nil, 1, false},
		{"app", "", nil, map[string]string{"gameplane.local/rcon-server-stale": ""}, 0, false},
		{"app", "", nil, map[string]string{"gameplane.local/rcon-server-live": "password"}, 0, false},
		{"app", "", map[string]string{"gameplane.local/backup-destination": "true"}, nil, 0, false},
		{"app", "kubernetes.io/service-account-token", nil, nil, 0, false},
		{"gameplane-sftp-service-token", "", nil, nil, 0, false},
		{"custom-host", "", nil, nil, 0, false},
		{"", "", nil, nil, 0, false},
	} {
		if ProviderSecretAllowed(tc.name, tc.typ, tc.labels, tc.annotations, tc.owners, "custom-host") != tc.want {
			t.Errorf("unexpected mod credential availability for %+v", tc)
		}
	}
}
