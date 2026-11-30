//go:build envtest

package controller

import (
	"context"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// TestSecurityOverrides_RestrictedRefusalReportsPending covers quickstart S5b
// step 3: under restricted mode, a refused override saved on a running server
// is reported failed and still shows on status.security as desired, with the
// running values as applied and pending true.
func TestSecurityOverrides_RestrictedRefusalReportsPending(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, secEnvRestrictedReconciler(t, ns))

	tmpl := secEnvTemplate(t, &gameplanev1alpha1.GameSecuritySpec{
		RunAsUser:  secInt(25000),
		RunAsGroup: secInt(25000),
		FSGroup:    secInt(25000),
	})
	if err := k8sClient.Create(context.Background(), buildGameServer(ns, "smp", tmpl.Name)); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}
	ss := secEnvWaitStatefulSet(t, ns, "smp")
	secEnvSeedPod(t, ss, map[string]string{securityAppliedAnnotation: ss.Spec.Template.Annotations[securityAppliedAnnotation]}, true)
	secEnvWaitStatusNudged(t, ns, "smp", func(st *gameplanev1alpha1.GameServerSecurityStatus) (bool, string) {
		if st.Applied == nil || st.Applied.RunAsUser.Value == nil || *st.Applied.RunAsUser.Value != 25000 {
			return false, "applied run-as user not recorded yet"
		}
		return true, ""
	})

	gs := getGameServer(t, ns, "smp")
	base := gs.DeepCopy()
	gs.Spec.Security = &gameplanev1alpha1.GameServerSecuritySpec{
		RunAsUser: &gameplanev1alpha1.SecurityIDOverride{UseImageDefault: secBool(true)},
	}
	if err := k8sClient.Patch(context.Background(), gs, client.MergeFrom(base)); err != nil {
		t.Fatalf("save refused override: %v", err)
	}

	eventually(t, func() (bool, string) {
		secEnvNudge(t, ns, "smp")
		got := getGameServer(t, ns, "smp")
		if got.Status.Phase != gameplanev1alpha1.GameServerPhaseFailed {
			return false, "phase is " + string(got.Status.Phase)
		}
		if msg := secEnvReadyMessage(got); msg != restrictedIdentityMessage {
			return false, "ready message is " + msg
		}
		st := got.Status.Security
		if st == nil || st.Desired == nil || st.Applied == nil {
			return false, "status.security not set"
		}
		if st.Desired.RunAsUser.Value != nil || st.Desired.RunAsUser.Source != gameplanev1alpha1.SecuritySourceImageDefaultOverride {
			return false, "desired run-as user does not show the saved image default"
		}
		if st.Applied.RunAsUser.Value == nil || *st.Applied.RunAsUser.Value != 25000 {
			return false, "applied run-as user is not the running value"
		}
		if !st.Pending {
			return false, "pending is false"
		}
		return true, ""
	})
}
