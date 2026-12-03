//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// TestCRD_Validation_* assert that the CRD OpenAPI schemas under
// operator/config/crd/ reject obviously-invalid specs at the
// kube-apiserver admission layer — no controller reconciliation is
// involved. We use kubectl apply -f - rather than the dynamic client
// because admission errors flow through kubectl's usual stderr surface,
// which is easier to assert against than to fish out of a typed client
// error.

func TestCRD_Validation_GameServerWithoutTemplate(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: e2e-validation-gs-no-template
  namespace: gameplane-games
spec:
  templateRef:
    name: ""
`
	expectAdmissionRejection(t, yaml, []string{"templateRef", "Required value", "MinLength", "name"})
}

func TestCRD_Validation_BackupScheduleBadCron(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: BackupSchedule
metadata:
  name: e2e-validation-bksched-badcron
  namespace: gameplane-games
spec:
  serverRef:
    name: any-server
  schedule: "not-a-cron"
  repoRef:
    name: e2e-restic-creds
    key: repo
`
	expectAdmissionRejection(t, yaml, []string{"schedule", "MinLength", "Invalid", "cron"})
}

func TestCRD_Validation_BackupRequiresServerRef(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: Backup
metadata:
  name: e2e-validation-bk-no-serverref
  namespace: gameplane-games
spec:
  repoRef:
    name: e2e-restic-creds
    key: repo
`
	expectAdmissionRejection(t, yaml, []string{"serverRef", "Required value", "missing"})
}

func TestCRD_Validation_GameTemplateRequiresImage(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: GameTemplate
metadata:
  name: e2e-validation-tmpl-no-image
spec:
  displayName: "no image"
  game: "busybox"
  version: "1"
`
	expectAdmissionRejection(t, yaml, []string{"image", "Required value", "MinLength"})
}

func TestCRD_Validation_GameTemplateDuplicateSRV(t *testing.T) {
	t.Parallel()

	// srv is a map-type list keyed by (service, protocol); the API server
	// rejects a second entry with the same pair. The port reference itself
	// is deliberately not checked at admission (see GameTemplateSpec.SRV).
	yaml := `apiVersion: gameplane.local/v1alpha1
kind: GameTemplate
metadata:
  name: e2e-validation-tmpl-dup-srv
spec:
  displayName: "dup srv"
  game: "busybox"
  version: "1"
  image: busybox:1.36
  ports:
    - name: game
      containerPort: 25565
      protocol: TCP
  srv:
    - service: minecraft
      protocol: tcp
      port: game
    - service: minecraft
      protocol: tcp
      port: game
      priority: 10
`
	expectAdmissionRejection(t, yaml, []string{"Duplicate value", "srv[1]"})
}

func TestCRD_Validation_DNSZoneHostedWithoutHostedSettings(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: DNSZone
metadata:
  name: e2e-validation-dnszone-hosted-no-settings
spec:
  zone: hosted-no-settings.e2e.example.com
  kind: Hosted
`
	expectAdmissionRejection(t, yaml, []string{"hosted is required when kind is Hosted"})
}

func TestCRD_Validation_DNSZoneHostedWithoutSOA(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: DNSZone
metadata:
  name: e2e-validation-dnszone-hosted-no-soa
spec:
  zone: hosted-no-soa.e2e.example.com
  kind: Hosted
  hosted:
    nameservers:
      - ns1.e2e.example.com
`
	expectAdmissionRejection(t, yaml, []string{"hosted.soa", "soa: Required value"})
}

func TestCRD_Validation_DNSZoneProviderWithoutCredentials(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: DNSZone
metadata:
  name: e2e-validation-dnszone-provider-no-creds
spec:
  zone: provider-no-creds.e2e.example.com
  kind: Provider
  provider: cloudflare
`
	expectAdmissionRejection(t, yaml, []string{"provider and credentialsSecretRef are required when kind is Provider"})
}

// expectAdmissionRejection runs `kubectl apply -f -` with the given
// YAML and asserts the apply errors out. The matchAny list is a set of
// substrings; the assertion passes when at least one of them appears in
// the kubectl output, so the test stays robust against minor wording
// differences across kube-apiserver versions while still proving the
// rejection was about the right field.
func expectAdmissionRejection(t *testing.T, yaml string, matchAny []string) {
	t.Helper()
	out, err := envInstance.KubectlWithStdin(t.Context(), yaml, "apply", "-f", "-")
	if err == nil {
		// Best-effort delete to keep the cluster clean for subsequent
		// tests; the apply we just made created a real CR.
		_, _ = envInstance.KubectlWithStdin(t.Context(), yaml, "delete", "-f", "-", "--ignore-not-found")
		t.Fatalf("CRD schema accepted a spec it must reject — the validation regressed in operator/api/v1alpha1/*_types.go (or the chart CRDs are stale; helm never upgrades crds/, recreate the cluster after CRD changes).\nyaml:\n%s\nkubectl output:\n%s",
			yaml, out)
		return
	}
	lower := strings.ToLower(out)
	for _, m := range matchAny {
		if strings.Contains(lower, strings.ToLower(m)) {
			return
		}
	}
	t.Fatalf("admission rejection did not mention any of %v\nkubectl output:\n%s", matchAny, out)
}

func TestCRD_Validation_TunnelServerAddrInvalid(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: e2e-validation-tunnel-bad-serveraddr
  namespace: gameplane-games
spec:
  templateRef:
    name: e2e-template-test
  networking:
    tunnel:
      provider: frp
      credentialsSecretRef:
        name: tunnel-creds
      frp:
        serverAddr: "invalid\"server.com\ninjection"
        remotePorts:
          - name: game
            remotePort: 30000
`
	expectAdmissionRejection(t, yaml, []string{"frp.serverAddr"})
}

func TestCRD_Validation_TunnelProxyNameInvalid(t *testing.T) {
	t.Parallel()

	yaml := `apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: e2e-validation-tunnel-bad-name
  namespace: gameplane-games
spec:
  templateRef:
    name: e2e-template-test
  networking:
    tunnel:
      provider: frp
      credentialsSecretRef:
        name: tunnel-creds
      frp:
        serverAddr: frp.example.com
        remotePorts:
          - name: INVALID-PORT-NAME
            remotePort: 30000
`
	expectAdmissionRejection(t, yaml, []string{"remotePorts[0].name"})
}

func TestCRD_Validation_TunnelServerAddrValid(t *testing.T) {
	t.Parallel()

	// Test FQDN
	yaml := `apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: e2e-validation-tunnel-fqdn
  namespace: gameplane-games
spec:
  templateRef:
    name: e2e-template-test
  networking:
    tunnel:
      provider: frp
      credentialsSecretRef:
        name: tunnel-creds
      frp:
        serverAddr: frp.example.com
        remotePorts:
          - name: game
            remotePort: 30000
`
	out, err := envInstance.KubectlWithStdin(t.Context(), yaml, "apply", "-f", "-")
	if err == nil {
		// Best-effort delete to keep the cluster clean
		_, _ = envInstance.KubectlWithStdin(t.Context(), yaml, "delete", "-f", "-", "--ignore-not-found")
	} else {
		t.Fatalf("CRD schema rejected a valid FQDN — the Pattern is too strict.\nyaml:\n%s\nkubectl output:\n%s", yaml, out)
	}

	// Test IPv4
	yaml = `apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: e2e-validation-tunnel-ipv4
  namespace: gameplane-games
spec:
  templateRef:
    name: e2e-template-test
  networking:
    tunnel:
      provider: frp
      credentialsSecretRef:
        name: tunnel-creds
      frp:
        serverAddr: 192.0.2.1
        remotePorts:
          - name: game
            remotePort: 30000
`
	out, err = envInstance.KubectlWithStdin(t.Context(), yaml, "apply", "-f", "-")
	if err == nil {
		// Best-effort delete
		_, _ = envInstance.KubectlWithStdin(t.Context(), yaml, "delete", "-f", "-", "--ignore-not-found")
	} else {
		t.Fatalf("CRD schema rejected a valid IPv4 — the Pattern is too strict.\nyaml:\n%s\nkubectl output:\n%s", yaml, out)
	}

	// Test absolute FQDN (trailing dot) — a valid DNS name for resolution
	// and for frpc's config, and must stay accepted.
	yaml = `apiVersion: gameplane.local/v1alpha1
kind: GameServer
metadata:
  name: e2e-validation-tunnel-fqdn-absolute
  namespace: gameplane-games
spec:
  templateRef:
    name: e2e-template-test
  networking:
    tunnel:
      provider: frp
      credentialsSecretRef:
        name: tunnel-creds
      frp:
        serverAddr: frp.example.com.
        remotePorts:
          - name: game
            remotePort: 30000
`
	out, err = envInstance.KubectlWithStdin(t.Context(), yaml, "apply", "-f", "-")
	if err == nil {
		// Best-effort delete
		_, _ = envInstance.KubectlWithStdin(t.Context(), yaml, "delete", "-f", "-", "--ignore-not-found")
	} else {
		t.Fatalf("CRD schema rejected a valid absolute FQDN — the Pattern is too strict.\nyaml:\n%s\nkubectl output:\n%s", yaml, out)
	}
}
