package controller

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func agentForChown() corev1.Container {
	return corev1.Container{
		Name: "agent",
		Args: []string{"--data-root=/data"},
		SecurityContext: &corev1.SecurityContext{
			Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		},
	}
}

func securityIDs(uid, gid, fs *int64) resolvedGameSecurity {
	return resolvedGameSecurity{
		RunAsUser:  securityIDResolved{Value: uid},
		RunAsGroup: securityIDResolved{Value: gid},
		FSGroup:    securityIDResolved{Value: fs},
	}
}

func TestWithAgentChown_GameUID(t *testing.T) {
	in := agentForChown()
	c := withAgentChown(in, securityIDs(ptrTo(int64(1000)), nil, ptrTo(int64(1000))), false)
	if !slices.Equal(c.Args, []string{"--data-root=/data", "--chown-uid=1000", "--chown-gid=1000"}) {
		t.Fatalf("args = %v", c.Args)
	}
	if got := c.SecurityContext.Capabilities; !slices.Equal(got.Add, []corev1.Capability{"CHOWN"}) || !slices.Equal(got.Drop, []corev1.Capability{"ALL"}) {
		t.Fatalf("capabilities = %+v", got)
	}
	if !slices.Equal(c.Command, []string{agentChownCommand}) {
		t.Fatalf("command = %v, want the CHOWN-capable binary", c.Command)
	}
	if len(in.SecurityContext.Capabilities.Add) != 0 {
		t.Fatal("input container was modified")
	}
	c = withAgentChown(agentForChown(), securityIDs(ptrTo(int64(1000)), ptrTo(int64(1001)), ptrTo(int64(1000))), false)
	if !slices.Contains(c.Args, "--chown-gid=1001") {
		t.Fatalf("runAsGroup must win over fsGroup: %v", c.Args)
	}
}

func TestWithAgentChown_Off(t *testing.T) {
	for name, tc := range map[string]struct {
		sec        resolvedGameSecurity
		restricted bool
	}{
		"restricted":    {securityIDs(ptrTo(int64(1000)), nil, ptrTo(int64(1000))), true},
		"image default": {securityIDs(nil, nil, ptrTo(int64(1000))), false},
		"root game":     {securityIDs(ptrTo(int64(0)), nil, nil), false},
	} {
		c := withAgentChown(agentForChown(), tc.sec, tc.restricted)
		if len(c.Args) != 1 || len(c.SecurityContext.Capabilities.Add) != 0 || len(c.Command) != 0 {
			t.Errorf("%s: chown enabled: args %v caps %+v", name, c.Args, c.SecurityContext.Capabilities)
		}
	}
}

// The capability binary does not start without CHOWN, so a container with no
// security context still gets the capability along with the command.
func TestWithAgentChown_NoSecurityContext(t *testing.T) {
	c := withAgentChown(corev1.Container{Name: "agent"}, securityIDs(ptrTo(int64(1000)), nil, nil), false)
	if c.SecurityContext == nil || c.SecurityContext.Capabilities == nil ||
		!slices.Equal(c.SecurityContext.Capabilities.Add, []corev1.Capability{"CHOWN"}) {
		t.Fatalf("security context = %+v", c.SecurityContext)
	}
	if !slices.Equal(c.Command, []string{agentChownCommand}) {
		t.Fatalf("command = %v", c.Command)
	}
}
