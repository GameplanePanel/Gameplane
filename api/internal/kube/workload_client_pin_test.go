package kube

import "testing"

func TestWorkloadClientPinIncludesManagementAndCredentialIdentity(t *testing.T) {
	ctx := t.Context()
	reg := NewRegistry("local")
	home, remote := &Client{}, &Client{}
	reg.Set("local", home)
	invalid := reg.PinWorkloadClient("remote")
	if invalid.Current(reg, "remote") || invalid.Client() != nil {
		t.Fatal("unregistered cluster produced a pin")
	}
	publish := func(id credentialIdentity) {
		t.Helper()
		op, err := reg.beginOperation(ctx, "remote")
		if err != nil {
			t.Fatal(err)
		}
		defer op.finish()
		if !op.publish(id, remote) {
			t.Fatal("could not publish workload client")
		}
	}
	id := credentialIdentity{uid: "registration", name: "credential", key: "kubeconfig"}
	publish(id)
	pin := reg.PinWorkloadClient("remote")
	if !pin.Current(reg, "remote") || pin.Client() != remote || pin.Current(reg, "local") || pin.Current(NewRegistry("local"), "remote") {
		t.Fatal("pin did not select the exact workload")
	}
	for _, edit := range []string{"management", "credential-name", "credential-key", "uid", "tracked", "workload", "deleted"} {
		reg.SetManagement(home)
		publish(id)
		before := reg.PinWorkloadClient("remote")
		next := id
		switch edit {
		case "management":
			reg.SetManagement(&Client{})
		case "credential-name":
			next.name += "-new"
			publish(next)
		case "credential-key":
			next.key += "-new"
			publish(next)
		case "uid":
			next.uid = "another-registration"
			publish(next)
		case "tracked":
			reg.SetWithUID("remote", id.uid, remote)
		case "workload":
			reg.SetWithUID("remote", id.uid, &Client{})
		case "deleted":
			reg.Remove("remote")
		}
		if before.Current(reg, "remote") {
			t.Fatalf("pin survived %s replacement", edit)
		}
	}
}
