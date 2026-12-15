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
