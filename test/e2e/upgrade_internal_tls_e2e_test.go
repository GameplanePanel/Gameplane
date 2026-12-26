//go:build e2e

package e2e

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// checkInternalTLSUpgrade verifies that an install from before the single
// install CA (spec 057) got one, that its running server moved to it by
// itself, and that the old CA stays for servers that have not moved.
func checkInternalTLSUpgrade(t *testing.T, ns, gs string) {
	t.Helper()
	ctx := t.Context()
	core := envInstance.K8s.CoreV1()
	installCA, err := core.Secrets("gameplane-system").Get(ctx, "gameplane-ca", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("the upgrade made no install CA: %v", err)
	}
	oldCA, err := core.Secrets("gameplane-system").Get(ctx, "gameplane-agent-ca", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("the upgrade removed the old agent CA, which servers that have not moved still need: %v", err)
	}
	if bytes.Equal(installCA.Data["ca.crt"], oldCA.Data["ca.crt"]) {
		t.Fatal("the install CA is the old agent CA")
	}
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		sec, err := core.Secrets(ns).Get(ctx, gs+"-agent-tls", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		if !bytes.Equal(sec.Data["ca.crt"], installCA.Data["ca.crt"]) {
			return false, "the agent still has a certificate of the old CA"
		}
		return true, ""
	})
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		status, err := core.ConfigMaps("gameplane-system").Get(ctx, "gameplane-pki-status", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		// The phase stays "transition" while the old CA exists.
		done := status.Data["phase"] == "transition" && status.Data["legacyAuthorities"] != "" && status.Data["problem"] == "" &&
			!strings.Contains(status.Data["legacyDependents"], ns+"/"+gs+"/agent")
		return done, fmt.Sprintf("status %v", status.Data)
	})
}
