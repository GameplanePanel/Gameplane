//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
)

const featureAccessSyslog = "e2e-features-syslog"

// PRI 134 is facility local0, severity info.
var featureAccessRFC5424 = regexp.MustCompile(`^<134>1 (\S+) (\S+) gameplane-audit - - - (\{.*\})$`)

// featureAccessRecord waits for the record holding marker and returns its MSG
// after checking the whole RFC 5424 line.
func featureAccessRecord(t *testing.T, transport, marker string) map[string]any {
	t.Helper()
	var record string
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		out, err := envInstance.Kubectl(t.Context(), "logs", "-n", featureAccessSystemNS, "deploy/"+featureAccessSyslog)
		if err != nil {
			return false, err.Error()
		}
		for line := range strings.Lines(out) {
			var entry struct {
				Transport string `json:"transport"`
				Record    string `json:"record"`
			}
			if strings.Contains(line, marker) && json.Unmarshal([]byte(line), &entry) == nil && entry.Transport == transport {
				record = entry.Record
				return true, ""
			}
		}
		return false, "no " + transport + " record with " + marker
	})
	parts := featureAccessRFC5424.FindStringSubmatch(record)
	if parts == nil {
		t.Fatalf("not an RFC 5424 record of the audit app: %q", record)
	}
	if _, err := time.Parse(time.RFC3339Nano, parts[1]); err != nil {
		t.Fatalf("record timestamp: %v", err)
	}
	var message map[string]any
	if err := json.Unmarshal([]byte(parts[3]), &message); err != nil {
		t.Fatalf("record message %q: %v", parts[3], err)
	}
	return message
}

// Not parallel: it installs the syslog bridge add-on.
func TestFeatureAccess_Syslog(t *testing.T) {
	featureAccessApply(t, "syslog-sink.yaml", nil)
	featureAccessRollout(t, featureAccessSystemNS, featureAccessSyslog)

	t.Run("tcp_with_tls", func(t *testing.T) {
		token := featureAccessName("fa-token")
		const bridge = "e2e-features-tls-bridge"
		featureAccessCertificate(t, featureAccessSystemNS, bridge, pki.Request{
			Identity: pki.Identity{Role: pki.RoleAuditBridge}, DNSNames: []string{bridge}, Serves: true})
		featureAccessApply(t, "syslog-tls-bridge.yaml",
			map[string]string{"IMAGE": featureAccessImage(t, "audit-syslog-bridge"), "TOKEN": token})
		featureAccessRollout(t, featureAccessSystemNS, bridge)
		port, stop := envInstance.PortForward(t, featureAccessSystemNS, "svc/"+bridge, 8514)
		t.Cleanup(stop)
		cli := &http.Client{Timeout: 30 * time.Second}
		// Two records on one connection check the octet-counted framing.
		for _, marker := range []string{featureAccessName("fa-tls-a"), featureAccessName("fa-tls-b")} {
			resp, raw := featureAccessSend(t, cli, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/", port),
				fmt.Sprintf(`{"target":%q}`, marker), map[string]string{"Authorization": "Bearer " + token})
			if resp.StatusCode != http.StatusNoContent {
				t.Fatalf("bridge: %d %s", resp.StatusCode, raw)
			}
			if got := featureAccessRecord(t, "tls", marker); got["target"] != marker {
				t.Fatalf("message %v", got)
			}
		}
	})

	t.Run("udp_from_the_chart", func(t *testing.T) {
		featureAddon(t, "gameplane-audit-syslog-bridge",
			"syslog.addr="+featureAccessSyslog+"."+featureAccessSystemNS+".svc:5514,syslog.network=udp")
		// A new API pod knows the bridge and its token from the start, instead
		// of up to two minutes later.
		if out, err := envInstance.Kubectl(t.Context(), "rollout", "restart", "-n", featureAccessSystemNS, "deploy/gameplane-api"); err != nil {
			t.Fatalf("restart the API: %v\n%s", err, out)
		}
		featureAccessRollout(t, featureAccessSystemNS, "gameplane-api")
		anon := featureAnonymous(t)
		marker := featureAccessName("fa-udp")
		featureAccessLogout(t, anon, marker, nil)
		got := featureAccessRecord(t, "udp", marker)
		if got["actor"] != "anonymous" || got["path"] != "/auth/logout" || got["method"] != http.MethodPost || got["hash"] == "" {
			t.Fatalf("audit event over syslog: %v", got)
		}

		t.Run("bridge_pod_is_hardened", func(t *testing.T) {
			featureAccessHardened(t, "gameplane-audit-syslog-bridge")
		})
	})
}
